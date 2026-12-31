package lambdalimits

import (
	"context"
	"errors"
	"os"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
)

// This file is for a function that connects to a secret. rdk emits it only to a project that has
// one with limits, as only that project then needs the client of Secrets Manager here. So no other
// file of the package may use anything of it.

// NewSecretRead returns a function that reads a secret's value by its label, with the function's
// own credentials: a secret is the same for every caller, and the credentials of a limit cannot
// read it. It gives the value, and AWS's id of that version. It does that and nothing else, so it
// does not give the credentials away. Call it after TakeCredentials.
func NewSecretRead() (func(ctx context.Context, arn, label string) (text, version string, err error), error) {
	return newSecretRead(hidden.Load())
}

func newSecretRead(own *aws.Credentials, options ...func(*secretsmanager.Options)) (func(ctx context.Context, arn, label string) (text, version string, err error), error) {
	region := os.Getenv("AWS_REGION")
	if own == nil {
		return nil, errors.New("there are no credentials: main has to call TakeCredentials first")
	}
	if region == "" {
		return nil, errors.New("AWS_REGION is not set")
	}
	client := secretsmanager.NewFromConfig(newCache(region, *own, nil).withCredentials(*own), options...)
	return func(ctx context.Context, arn, label string) (string, string, error) {
		out, err := client.GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{SecretId: &arn, VersionStage: &label})
		if err != nil {
			return "", "", err
		}
		return aws.ToString(out.SecretString), aws.ToString(out.VersionId), nil
	}, nil
}
