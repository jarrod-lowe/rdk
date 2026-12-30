package secret

import (
	"context"
	"errors"
	"os"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
)

// Own reads with the credentials that are in the function's environment. A function with limits
// has none there, and package lambdalimits has a Read for it.
func Own() (Read, error) { return own() }

func own(options ...func(*secretsmanager.Options)) (Read, error) {
	region := os.Getenv("AWS_REGION")
	if region == "" {
		return nil, errors.New("AWS_REGION is not set")
	}
	client := secretsmanager.New(secretsmanager.Options{Region: region, Credentials: aws.CredentialsProviderFunc(fromEnvironment)}, options...)
	return func(ctx context.Context, arn, label string) (string, string, error) {
		out, err := client.GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{SecretId: &arn, VersionStage: &label})
		if err != nil {
			return "", "", err
		}
		return aws.ToString(out.SecretString), aws.ToString(out.VersionId), nil
	}, nil
}

// fromEnvironment is where Lambda puts them. The SDK's package config looks in more places, and
// brings more modules with it.
func fromEnvironment(context.Context) (aws.Credentials, error) {
	c := aws.Credentials{AccessKeyID: os.Getenv("AWS_ACCESS_KEY_ID"), SecretAccessKey: os.Getenv("AWS_SECRET_ACCESS_KEY"), SessionToken: os.Getenv("AWS_SESSION_TOKEN"), Source: "environment"}
	if !c.HasKeys() {
		return c, errors.New("there are no credentials in the environment")
	}
	return c, nil
}
