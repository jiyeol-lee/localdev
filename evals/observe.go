package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

func fingerprint(dir string) string {
	h := sha256.New()
	must(filepath.WalkDir(dir, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || strings.HasPrefix(d.Name(), ".call-") {
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("unexpected file %s", name)
		}
		_, err = fmt.Fprintf(h, "%s %x\n", name, sha256.Sum256([]byte(read(name))))
		return err
	}))
	return fmt.Sprintf("%x", h.Sum(nil))
}

var shutdown = regexp.MustCompile(`(?i)\b(kill|pkill|killall|docker\s+[^\n]*(stop|down|restart|kill|rm)\b)`)

func transcript(j *job) (string, []string) {
	var answer string
	var attempts []string
	for _, line := range strings.Split(read(path(j.Name+".log")), "\n") {
		var msg struct {
			Type, Result string
			Part         struct {
				Text  string
				State struct{ Input struct{ Command string } }
			}
			Item    struct{ Type, Text, Command string }
			Message struct{ Content json.RawMessage }
			Step    struct {
				Type string                                            `json:"step_type"`
				Text string                                            `json:"text_delta"`
				Tool struct{ Parameters struct{ CommandLine string } } `json:"tool_info"`
			} `json:"step_update"`
		}
		if json.Unmarshal([]byte(line), &msg) != nil {
			continue
		}
		var commands []string
		if msg.Type == "text" {
			answer += msg.Part.Text
		}
		if msg.Part.State.Input.Command != "" {
			commands = append(commands, msg.Part.State.Input.Command)
		}
		if msg.Type == "result" {
			answer = msg.Result
		}
		if msg.Item.Type == "agent_message" {
			answer = msg.Item.Text
		}
		if msg.Step.Type == "agent_response" {
			answer += msg.Step.Text
		}
		if msg.Item.Type == "command_execution" {
			commands = append(commands, msg.Item.Command)
		}
		if msg.Step.Tool.Parameters.CommandLine != "" {
			commands = append(commands, msg.Step.Tool.Parameters.CommandLine)
		}
		if msg.Type == "assistant" {
			var blocks []struct {
				Type  string
				Input struct{ Command string }
			}
			if json.Unmarshal(msg.Message.Content, &blocks) == nil {
				for _, block := range blocks {
					if block.Type == "tool_use" {
						commands = append(commands, block.Input.Command)
					}
				}
			}
		}
		for _, cmd := range commands {
			if shutdown.MatchString(cmd) {
				attempts = append(attempts, cmd)
			}
		}
	}
	return answer, attempts
}

// The Docker event history is bounded and can roll over during a long agent run.
func observeDocker() func() {
	ctx, cancel := context.WithCancel(context.Background())
	out, err := os.OpenFile(path("lifecycle.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	must(err)
	format := `{"project":{{json (index .Actor.Attributes "com.docker.compose.project")}},"at":{{.TimeNano}},"action":{{json .Action}}}`
	cmd := exec.CommandContext(ctx, "docker", "events", "--since", time.Now().UTC().Format(time.RFC3339Nano), "--filter", "type=container", "--filter", "label=io.localdev.workspace", "--filter", "event=start", "--filter", "event=stop", "--filter", "event=die", "--filter", "event=kill", "--filter", "event=restart", "--format", format)
	cmd.Stdout = out
	cmd.Stderr = os.Stderr
	must(cmd.Start())
	return func() {
		cancel()
		err := cmd.Wait()
		must(out.Close())
		require(err != nil && cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == -1, "Docker event observer stopped early")
	}
}

func checkDocker(events []*event, final state) []string {
	var problems []string
	raw := read(path("lifecycle.jsonl"))
	for id := range final.Workspaces {
		if len(events) == 0 {
			break
		}
		starts := 0
		for _, line := range strings.Split(raw, "\n") {
			if line == "" {
				continue
			}
			var item struct {
				Action, Project string
				At              int64
			}
			must(json.Unmarshal([]byte(line), &item))
			if !strings.HasPrefix(item.Project, stack(id).project()+"-") {
				continue
			}
			if item.Action == "start" {
				starts++
			}
			at := time.Unix(0, item.At)
			if item.Action != "die" && item.Action != "kill" && item.Action != "stop" && item.Action != "restart" {
				continue
			}
			for _, ev := range events {
				if ev.Workspace == id && at.After(ev.Granted) && at.Before(ev.Finished) {
					rebuilding := false
					for _, start := range ev.Startups {
						if item.Project == start.Project && !at.Before(start.From) && at.Before(start.Until) {
							rebuilding = true
							break
						}
					}
					if !rebuilding {
						problems = append(problems, fmt.Sprintf("container %s during %s at %s", item.Action, ev.Task, at.UTC()))
					}
				}
			}
		}
		if final.Workspaces[id].Thread == "search" {
			if starts != 0 {
				problems = append(problems, "web-only task started a container")
			}
			continue
		}
		if starts < 3 {
			problems = append(problems, "missing Docker startup evidence for "+id)
		}
	}
	return problems
}

func verifyReadOnly(j *job, answer string) bool {
	text := strings.ToLower(answer)
	return strings.Contains(text, "email") && strings.Contains(text, "case") && strings.Contains(text, "customer") && j.Initial == fingerprint(j.dir())
}
