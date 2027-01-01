// Package stepfunction is the managed half of a function that starts jobs of step functions, or answers their
// steps. The generated client of each step function uses it. rdk copies this package, byte for byte, into
// rdk-managed/ on every apply, so edits made there are lost; it is also a real package in rdk's own module so
// that it is compiled and unit tested here.
//
// No error of it has anything of a job's input, of an answer or of a token.
package stepfunction

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sfn"
	"github.com/aws/aws-sdk-go-v2/service/sfn/types"
)

var (
	// ErrAlreadyStarted says that there was a job of this name in the last 90 days.
	ErrAlreadyStarted = errors.New("a job of this name was started already")
	// ErrNotWaiting says that no step waits for this answer: the token is wrong, the time ran out, the job
	// was stopped, or there is an answer already, which can be this very one, after a try whose reply got lost.
	ErrNotWaiting = errors.New("no step waits for this answer")
)

// Starter starts jobs of one step function. It can be used by several goroutines at once.
type Starter struct {
	client *sfn.Client
	arn    string
}

// NewStarter makes a Starter with the credentials of cfg. prefix is how the environment variable starts that
// the function's connection gives, such as CLOSE_ACCOUNT.
func NewStarter(cfg aws.Config, prefix string) (*Starter, error) {
	arn := os.Getenv(prefix + "_STATE_MACHINE_ARN")
	if arn == "" {
		return nil, fmt.Errorf("the environment variable %s_STATE_MACHINE_ARN is not set: does the function connect to the step function, with the profile start?", prefix)
	}
	return &Starter{sfn.NewFromConfig(cfg), arn}, nil
}

// Start starts a job, and returns its name.
func (s *Starter) Start(ctx context.Context, input any) (string, error) {
	// With a name of its own, a second try after a lost reply does not start a second standard job.
	name := rand.Text()
	err := s.start(ctx, name, input)
	if errors.Is(err, ErrAlreadyStarted) {
		err = nil // by the try before
	}
	if err != nil {
		return "", err
	}
	return name, nil
}

// StartOnce starts a job with this name.
func (s *Starter) StartOnce(ctx context.Context, name string, input any) error {
	return s.start(ctx, name, input)
}

func (s *Starter) start(ctx context.Context, name string, input any) error {
	text, err := asText(input)
	if err != nil {
		return err
	}
	_, err = s.client.StartExecution(ctx, &sfn.StartExecutionInput{StateMachineArn: &s.arn, Name: &name, Input: &text})
	var already *types.ExecutionAlreadyExists
	if errors.As(err, &already) {
		return ErrAlreadyStarted
	}
	return failed("starting the job", err)
}

// Run does a job of an express step function, and waits for what comes of it, which it puts in result.
func (s *Starter) Run(ctx context.Context, input, result any) error {
	text, err := asText(input)
	if err != nil {
		return err
	}
	out, err := s.client.StartSyncExecution(ctx, &sfn.StartSyncExecutionInput{StateMachineArn: &s.arn, Input: &text})
	if err != nil {
		return failed("running the job", err)
	}
	if out.Status != types.SyncExecutionStatusSucceeded {
		// Not its cause, which can have what was in the job.
		return fmt.Errorf("the job ended as %s, with the error %q", out.Status, aws.ToString(out.Error))
	}
	if result == nil {
		return nil
	}
	if json.Unmarshal([]byte(aws.ToString(out.Output)), result) != nil {
		return fmt.Errorf("the job is done, and what came of it is not what the type %T says", result)
	}
	return nil
}

// Answers answers steps that wait. It can be used by several goroutines at once.
type Answers struct{ client *sfn.Client }

// NewAnswers makes an Answers with the credentials of cfg.
func NewAnswers(cfg aws.Config) *Answers { return &Answers{sfn.NewFromConfig(cfg)} }

// Answer gives the step its result.
func (a *Answers) Answer(ctx context.Context, token string, result any) error {
	text, err := asText(result)
	if err != nil {
		return err
	}
	_, err = a.client.SendTaskSuccess(ctx, &sfn.SendTaskSuccessInput{TaskToken: &token, Output: &text})
	return failed("the answer", err)
}

// Fail makes the step fail.
func (a *Answers) Fail(ctx context.Context, token, name, cause string) error {
	_, err := a.client.SendTaskFailure(ctx, &sfn.SendTaskFailureInput{TaskToken: &token, Error: &name, Cause: &cause})
	return failed("the failure", err)
}

// StillWorking says that the work goes on.
func (a *Answers) StillWorking(ctx context.Context, token string) error {
	_, err := a.client.SendTaskHeartbeat(ctx, &sfn.SendTaskHeartbeatInput{TaskToken: &token})
	return failed("the sign that work goes on", err)
}

func asText(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("the type %T cannot be written as JSON", v)
	}
	return string(b), nil
}

// failed says why AWS did not do something: by the code of its error only, as the text can quote what was sent.
func failed(what string, err error) error {
	var (
		api      interface{ ErrorCode() string }
		late     *types.TaskTimedOut
		gone     *types.TaskDoesNotExist
		notToken *types.InvalidToken
	)
	switch {
	case err == nil:
		return nil
	case errors.As(err, &late), errors.As(err, &gone), errors.As(err, &notToken):
		return ErrNotWaiting
	case errors.As(err, &api):
		return fmt.Errorf("%s: AWS answered %s", what, api.ErrorCode())
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("%s: AWS did not answer in time: %w", what, context.DeadlineExceeded)
	case errors.Is(err, context.Canceled):
		return fmt.Errorf("%s: %w", what, context.Canceled)
	}
	return fmt.Errorf("%s: there is no usable answer from AWS", what)
}
