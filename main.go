package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	// version must match the release tag without its leading v. The upgrade
	// command compares it with the tags of the repository.
	version        = "1.0.0"
	daemonRole     = "localdev:daemon"
	supervisorRole = "localdev:supervisor"
)

const usage = `Localdev coordinates development services for coding agents through MCP.

Usage:
  localdev install HARNESS [--config PATH]  Register Localdev with a coding harness
  localdev doctor [--config PATH]           Check the project and harness connections
  localdev validate [--config PATH]         Check the configuration files
  localdev upgrade                          Install the latest release if it is newer

Options:
  -h, --help     Show this help
  -v, --version  Print the application version

Use -h or --help after a command for details. Once connected, ask your
agent to use Localdev's built-in tools and your configured project tools.`

const defaultConfigHelp = `Without --config, Localdev reads config.json or config.jsonc from
$XDG_CONFIG_HOME/localdev, or ~/.config/localdev when XDG_CONFIG_HOME is unset.`

var commandHelp = map[string]string{
	"install": `Usage: localdev install HARNESS [--config PATH]
Register the MCP server with codex, claude, antigravity, opencode or --all.
Restart the harness after installation. Existing registrations with different
settings are preserved.
` + defaultConfigHelp,
	"doctor": `Usage: localdev doctor [--config PATH]
Check Git repositories, configured Docker and Compose dependencies, daemon
connectivity and installed harness registrations. This check can start the daemon.
` + defaultConfigHelp,
	"validate": `Usage: localdev validate [--config PATH]
Check that the configuration, and the personal.json beside it, parse and pass
Localdev's rules. This reads the files only. It starts no daemon and creates
no state.
` + defaultConfigHelp,
	"upgrade": `Usage: localdev upgrade
Compare this version with the newest vMAJOR.MINOR.PATCH tag of
https://` + module + `. When the tag is newer, build it
with "go install" and put it in place of this binary. Otherwise change nothing.
Release services and stop the daemon with daemon_stop before upgrading, then
restart the harnesses.`,
	"mcp": `Usage: localdev mcp [--config PATH] [--data-home DIR]
Start the stdio MCP server for a harness. --data-home overrides XDG_DATA_HOME.
Use install for automatic registration.
` + defaultConfigHelp,
}

// options reads the flags that follow a command. Only mcp accepts --data-home,
// and upgrade reads no configuration.
func options(command string, args []string) (config, dataHome string, err error) {
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	if command != "upgrade" {
		flags.StringVar(&config, "config", "", "")
	}
	if command == "mcp" {
		flags.StringVar(&dataHome, "data-home", "", "")
	}
	if err = flags.Parse(args); err == nil && flags.NArg() > 0 {
		err = fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}
	if err != nil {
		err = fmt.Errorf("%w\n%s", err, commandHelp[command])
	}
	return config, dataHome, err
}

func childProcess(ctx context.Context, binary, role string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Args[0] = role
	return cmd
}

func (c Config) socket() string {
	return filepath.Join(c.data, "daemon.sock")
}

func closeLogged(resource io.Closer) {
	if err := resource.Close(); err != nil {
		log.Printf("close %T: %v", resource, err)
	}
}

func daemon(c Config) error {
	lock, err := os.OpenFile(filepath.Join(c.data, "daemon.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer closeLogged(lock)
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return err
	}
	if conn, err := net.Dial("unix", c.socket()); err == nil {
		closeLogged(conn)
		return errors.New("another daemon is listening on " + c.socket())
	} else if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ECONNREFUSED) {
		return err
	}
	e, err := openEngine(c)
	if err != nil {
		return err
	}
	defer closeLogged(e.db)
	e.supervisor, err = os.Executable()
	if err != nil {
		return err
	}
	e.reap()
	if err = os.Remove(c.socket()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	listener, err := net.Listen("unix", c.socket())
	if err != nil {
		return err
	}
	if err = os.Chmod(c.socket(), 0600); err != nil {
		return errors.Join(err, listener.Close())
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer func() { stop(); e.workers.Wait() }()
	srv := http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req Request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		data, err := e.call(r.Context(), req)
		result := Result{Data: data}
		if err != nil {
			result.Error = err.Error()
		}
		if encodeErr := json.NewEncoder(w).Encode(result); encodeErr != nil {
			log.Printf("send tool result: %v", encodeErr)
		}
		if req.Name == "daemon_stop" && err == nil {
			stop()
		}
	})}
	complete := make(chan error, 1)
	go func() {
		for {
			select {
			case <-ctx.Done():
				complete <- srv.Shutdown(context.Background())
				return
			case <-time.After(200 * time.Millisecond):
				e.dispatch(ctx)
				e.reap()
			}
		}
	}()
	err = srv.Serve(listener)
	if errors.Is(err, http.ErrServerClosed) {
		return <-complete
	}
	return err
}
func connect(ctx context.Context, c Config) (net.Conn, error) {
	dial := func() (net.Conn, error) { return new(net.Dialer).DialContext(ctx, "unix", c.socket()) }
	if conn, err := dial(); err == nil {
		return conn, nil
	}
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(c.data, "daemon.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	defer closeLogged(f)
	proc := childProcess(context.Background(), self, daemonRole, c.path)
	proc.Stdout = f
	proc.Stderr = f
	proc.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err = proc.Start(); err != nil {
		return nil, err
	}
	if err = proc.Process.Release(); err != nil {
		return nil, err
	}
	for range 100 {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		time.Sleep(100 * time.Millisecond)
		if conn, err := dial(); err == nil {
			return conn, nil
		}
	}
	return nil, fmt.Errorf("daemon unavailable. Check %s", f.Name())
}
func invoke(ctx context.Context, c Config, r Request) Result {
	r.Digest = c.digest
	if r.Lease == "" && (r.Name == "session_release" || r.Name == "session_continue" || c.Tools[r.Name].Action == "stop") {
		check := r
		check.Name = "_lease"
		result := invoke(ctx, c, check)
		if result.Error != "" {
			return result
		}
		r.Lease, _ = result.Data.(string)
	}
	b, err := json.Marshal(r)
	if err != nil {
		return Result{Error: err.Error()}
	}
	req, err := http.NewRequestWithContext(ctx, "POST", "http://local/tool", bytes.NewReader(b))
	if err != nil {
		return Result{Error: err.Error()}
	}
	tr := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return connect(ctx, c) }}
	resp, err := tr.RoundTrip(req)
	if err != nil {
		return Result{Error: err.Error()}
	}
	defer closeLogged(resp.Body)
	var res Result
	if err = json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return Result{Error: err.Error()}
	}
	return res
}
func serve(ctx context.Context, c Config) error {
	thread := os.Getenv("LOCALDEV_THREAD")
	caller := newClient()
	var audit *json.Encoder
	if path := os.Getenv("LOCALDEV_MCP_LOG"); path != "" {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		defer closeLogged(f)
		audit = json.NewEncoder(f)
	}
	trace := func(name, phase string, a Args, res Result) {
		if audit == nil {
			return
		}
		entry := map[string]any{"at": time.Now().UTC(), "thread": thread, "workspace": a.Workspace, "tool": name, "phase": phase, "failed": res.Error != ""}
		if data, ok := res.Data.(map[string]any); ok {
			if name == "workspace_create" {
				entry["workspace"] = data["ID"]
			}
			if op, ok := data["operationId"].(string); ok {
				entry["operationId"] = op
				entry["workspace"] = data["workspace"]
				entry["status"] = data["status"]
			}
		}
		if err := audit.Encode(entry); err != nil {
			log.Printf("MCP audit: %v", err)
		}
	}
	s := mcp.NewServer(&mcp.Implementation{Name: "localdev", Version: version}, &mcp.ServerOptions{Instructions: workflow})
	add := func(name, desc string) {
		if (thread != "" || os.Getenv("LOCALDEV_RESTRICTED") == "1") && (name == "daemon_stop" || name == "workspace_cleanup") {
			return
		}
		mcp.AddTool(s, &mcp.Tool{Name: name, Description: desc}, func(ctx context.Context, _ *mcp.CallToolRequest, a Args) (*mcp.CallToolResult, any, error) {
			trace(name, "start", a, Result{})
			res := invoke(ctx, c, Request{Name: name, Args: a, Thread: thread, Client: caller})
			trace(name, "end", a, res)
			b, err := json.Marshal(res)
			if err != nil {
				return nil, nil, err
			}
			return &mcp.CallToolResult{IsError: res.Error != "", Content: []mcp.Content{&mcp.TextContent{Text: string(b)}}}, nil, nil
		})
	}
	for n, d := range builtins {
		add(n, d)
	}
	for n, t := range c.Tools {
		add(n, t.Description)
	}
	return s.Run(ctx, &mcp.StdioTransport{})
}
func validateCommand(args []string) error {
	path, _, err := options("validate", args)
	if err != nil {
		return err
	}
	c, err := load(path)
	if err != nil {
		return err
	}
	fmt.Printf("%s is valid (%d repositories, %d tools)\n", c.path, len(c.Repositories), len(c.Tools))
	return nil
}

func main() {
	if err := run(os.Args[0], os.Args[1:]); err != nil {
		log.Fatal(err)
	}
}

func run(program string, args []string) error {
	if len(args) == 0 {
		fmt.Println(usage)
		return nil
	}
	switch program {
	case supervisorRole:
		return supervise(exec.Command(args[0], args[1:]...))
	case daemonRole:
		c, err := load(args[0])
		if err != nil {
			return err
		}
		return daemon(c)
	}
	switch args[0] {
	case "-h", "--help":
		fmt.Println(usage)
		return nil
	case "-v", "--version":
		fmt.Println("localdev", version)
		return nil
	}
	help, ok := commandHelp[args[0]]
	if !ok {
		return fmt.Errorf("unknown command %q. Run localdev --help", args[0])
	}
	if len(args) >= 2 && (args[1] == "-h" || args[1] == "--help") {
		fmt.Println(help)
		return nil
	}
	switch args[0] {
	case "install", "doctor":
		return setupCommand(args)
	case "validate":
		return validateCommand(args[1:])
	case "upgrade":
		return upgradeCommand(args[1:])
	}
	config, dataHome, err := options("mcp", args[1:])
	if err != nil {
		return err
	}
	if dataHome != "" {
		if err = os.Setenv("XDG_DATA_HOME", dataHome); err != nil {
			return err
		}
	}
	c, err := load(config)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(c.data, 0700); err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	return serve(ctx, c)
}
