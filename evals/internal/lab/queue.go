package lab

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// The endpoint is private to the workspace. No cloud credentials or endpoint fallback.
func queue(ctx context.Context, name, action string, args url.Values, out any) error {
	const endpoint = "http://sqs:4100/"
	args.Set("Action", action)
	args.Set("QueueUrl", endpoint+"100010001000/"+name)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(args.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer closeResponse(resp.Body)
	if resp.StatusCode != 200 {
		return fmt.Errorf("%s %s: %s", action, name, resp.Status)
	}
	if out != nil {
		return xml.NewDecoder(resp.Body).Decode(out)
	}
	_, err = io.Copy(io.Discard, resp.Body)
	return err
}
func Send(ctx context.Context, name string, job Job) error {
	b, err := json.Marshal(job)
	if err != nil {
		return err
	}
	return queue(ctx, name, "SendMessage", url.Values{"MessageBody": {string(b)}}, nil)
}

func Consume(input, output string, process func(context.Context, *Job) error) {
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		err := receive(ctx, input, output, process)
		cancel()
		if err != nil {
			log.Printf("%s: %v", input, err)
			time.Sleep(time.Second)
		}
	}
}

func receive(ctx context.Context, input, output string, process func(context.Context, *Job) error) error {
	var batch struct {
		Messages []struct{ Body, ReceiptHandle string } `xml:"ReceiveMessageResult>Message"`
	}
	err := queue(ctx, input, "ReceiveMessage", url.Values{"MaxNumberOfMessages": {"1"}, "WaitTimeSeconds": {"2"}}, &batch)
	if err != nil {
		return err
	}
	for _, msg := range batch.Messages {
		var job Job
		if err = json.Unmarshal([]byte(msg.Body), &job); err != nil {
			return err
		}
		if err = process(ctx, &job); err != nil {
			return err
		}
		if output != "" {
			if err = Send(ctx, output, job); err != nil {
				return err
			}
		}
		data, err := json.Marshal(job)
		if err != nil {
			return err
		}
		if err = Save(string(data)); err != nil {
			return err
		}
		if err = queue(ctx, input, "DeleteMessage", url.Values{"ReceiptHandle": {msg.ReceiptHandle}}, nil); err != nil {
			return err
		}
		log.Printf("%s completed job %s", input, job.ID)
	}
	return nil
}
