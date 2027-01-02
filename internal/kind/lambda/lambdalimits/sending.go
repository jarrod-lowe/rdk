package lambdalimits

import (
	"context"
	"errors"
	"os"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
)

// This file is for a function that sends messages of the project's schemas to a queue. rdk emits it only to a project that
// has one with limits, as only that project then needs the client of SQS here. So no other file of the package may use
// anything of it.

// NewSend returns a function that sends one message, with the function's own credentials: the credentials of a limit
// cannot send to a queue. It does that and nothing else, so it does not give the credentials away. Call it after
// TakeCredentials.
func NewSend() (func(ctx context.Context, queueURL, body string) error, error) {
	return newSend(hidden.Load())
}

func newSend(own *aws.Credentials, options ...func(*sqs.Options)) (func(ctx context.Context, queueURL, body string) error, error) {
	region := os.Getenv("AWS_REGION")
	if own == nil {
		return nil, errors.New("there are no credentials: main has to call TakeCredentials first")
	}
	if region == "" {
		return nil, errors.New("AWS_REGION is not set")
	}
	client := sqs.NewFromConfig(newCache(region, *own, nil).withCredentials(*own), options...)
	return func(ctx context.Context, queueURL, body string) error {
		_, err := client.SendMessage(ctx, &sqs.SendMessageInput{QueueUrl: &queueURL, MessageBody: &body})
		return err
	}, nil
}
