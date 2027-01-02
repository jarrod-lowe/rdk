// Package sender is the managed half of a function that sends messages to queues. The generated client of each queue
// whose connection names schemas uses it. rdk copies this package, byte for byte, into rdk-managed/ on every apply, so
// edits made there are lost; it is also a real package in rdk's own module so that it is compiled and unit tested here.
//
// No error of it has anything of a message.
package sender

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
)

// Send gives SQS one message. A function without limits has Own, and one with limits a function of package
// lambdalimits, which has the credentials.
type Send func(ctx context.Context, queueURL, body string) error

// Own sends with the credentials of cfg.
func Own(cfg aws.Config) Send {
	client := sqs.NewFromConfig(cfg)
	return func(ctx context.Context, queueURL, body string) error {
		_, err := client.SendMessage(ctx, &sqs.SendMessageInput{QueueUrl: &queueURL, MessageBody: &body})
		return err
	}
}

// Queue sends to one queue. It can be used by several goroutines at once.
type Queue struct {
	url  string
	send Send
}

// New makes a Queue. prefix is how the environment variable starts that the function's connection gives, such as
// INDEX_MAIL.
func New(prefix string, send Send) (*Queue, error) {
	url := os.Getenv(prefix + "_QUEUE_URL")
	if url == "" {
		return nil, fmt.Errorf("the environment variable %s_QUEUE_URL is not set: does the function connect to the queue, with the profile send?", prefix)
	}
	return &Queue{url, send}, nil
}

// Send sends the message as JSON.
func (q *Queue) Send(ctx context.Context, message any) error {
	body, err := json.Marshal(message)
	if err != nil {
		return fmt.Errorf("the type %T cannot be written as JSON", message) // the error itself can have the value
	}
	return failed(q.send(ctx, q.url, string(allowed(body))))
}

// allowed writes the two characters that JSON may have as they are, and SQS refuses, in JSON's other way. They can only
// be in a text, and no escape ends before one, so what the JSON says stays the same.
func allowed(body []byte) []byte {
	body = bytes.ReplaceAll(body, []byte("\ufffe"), []byte(`\ufffe`))
	return bytes.ReplaceAll(body, []byte("\uffff"), []byte(`\uffff`))
}

// failed says why AWS did not take the message: by the code of its error only, as the text can quote what was sent.
func failed(err error) error {
	const what = "sending to the queue"
	var api interface{ ErrorCode() string }
	switch {
	case err == nil:
		return nil
	case errors.As(err, &api):
		return fmt.Errorf("%s: AWS answered %s", what, api.ErrorCode())
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("%s: AWS did not answer in time: %w", what, context.DeadlineExceeded)
	case errors.Is(err, context.Canceled):
		return fmt.Errorf("%s: %w", what, context.Canceled)
	}
	return fmt.Errorf("%s: there is no usable answer from AWS", what)
}
