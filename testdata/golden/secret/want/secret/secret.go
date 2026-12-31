// Package secret is the managed half of a function that reads secrets. It gets a secret's value
// from AWS Secrets Manager with the function's own credentials, keeps it in memory for some
// minutes, and hands it over in a form that a log does not show. rdk copies this package, byte
// for byte, into rdk-managed/ on every apply, so edits made there are lost; it is also a real
// package in rdk's own module so that it is compiled and unit tested here.
//
// Two rules hold everywhere in it. A value is never in a log, an error or a file: only Reveal
// gives it. And every read names the label of the value that it wants, as the function's role may
// read no other.
package secret

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws/retry"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

// The labels that Secrets Manager puts on the value in use, and on the one before it.
const (
	Current  = "AWSCURRENT"
	Previous = "AWSPREVIOUS"
)

const (
	// keepFor is how long a value is used before the function asks for it again. So a new value
	// is in use everywhere after this time.
	keepFor = 5 * time.Minute
	// surviveFor is how old a value may get while AWS does not answer.
	surviveFor = time.Hour
	// tryAgainAfter is how long the function goes on with an older value before it asks again. A
	// call that cannot be answered would else make every invocation slow.
	tryAgainAfter = 30 * time.Second
	// waitFor is how long it waits for an answer, if it has an older value to go on with.
	waitFor = 5 * time.Second
)

// ErrNotSet says that the secret is there and has no value yet. Compare with errors.Is.
var ErrNotSet = errors.New("the secret has no value yet")

// Values is what a secret holds.
type Values struct {
	// Current is the value in use: sign, or log in, with this one.
	Current Value
	// Previous is the value from before the last replacement, or nil if there is none. Accept it
	// beside Current when you check something that was made with the secret.
	Previous *Value
}

// Read gets one value by its label, and AWS's id of that version.
type Read = func(ctx context.Context, arn, label string) (text, version string, err error)

// Source is one secret of the function.
type Source struct {
	name, variable string
	open           func() (Read, error)
	now            func() time.Time

	// turn holds the rest: whoever has put something in it. A channel and not a mutex, as one that
	// waits can then give up.
	turn    chan struct{}
	read    Read
	values  Values
	have    bool
	readAt  time.Time // when AWS gave the values
	nextTry time.Time // the values are used without a question until then
}

// New makes a Source. The generated code calls it. name is the definition's, variable the
// environment variable that has the secret's ARN, and open is Own, or what package lambdalimits
// has for a function with limits. Nothing is read, or opened, before the first Get.
func New(name, variable string, open func() (Read, error)) *Source {
	// Round takes the monotonic clock out of the time: it can stand still while Lambda has the
	// function frozen.
	return &Source{name: name, variable: variable, open: open, now: func() time.Time { return time.Now().Round(0) }, turn: make(chan struct{}, 1)}
}

// Get returns the values. It asks AWS if it has none, or if they are older than five minutes. If
// AWS does not answer, it goes on with those it has until they are an hour old, and says so in the
// log. If AWS refuses, or if the secret is gone, that is an error at once.
func (s *Source) Get(ctx context.Context) (Values, error) {
	select {
	case s.turn <- struct{}{}:
		defer func() { <-s.turn }()
	case <-ctx.Done():
		return Values{}, fmt.Errorf("read the secret %s: %w", s.name, ctx.Err())
	}

	now := s.now()
	if s.have && !now.Before(s.readAt) && now.Before(s.nextTry) {
		return s.values, nil
	}
	values, err := s.fetch(ctx)
	if err == nil {
		s.values, s.have, s.readAt, s.nextTry = values, true, now, now.Add(keepFor)
		return values, nil
	}
	if ctx.Err() != nil {
		return Values{}, fmt.Errorf("read the secret %s: %w", s.name, ctx.Err()) // the caller gave up, which says nothing of AWS
	}
	age := now.Sub(s.readAt)
	if s.have && noAnswer(err) && age >= 0 && age < surviveFor {
		s.nextTry = earlier(now.Add(tryAgainAfter), s.readAt.Add(surviveFor))
		slog.WarnContext(ctx, "a secret could not be read again, so the function goes on with the value that it has",
			"secret", s.name, "read_minutes_ago", math.Floor(age.Minutes()), "error", said(err))
		return s.values, nil
	}
	s.values, s.have = Values{}, false
	switch {
	case notSet(err):
		return Values{}, fmt.Errorf("%w: %s. An administrator sets it with rdk-managed/pipeline/secret.sh", ErrNotSet, s.name)
	case errors.As(err, new(ownError)):
		return Values{}, fmt.Errorf("read the secret %s: %w", s.name, err)
	}
	return Values{}, fmt.Errorf("read the secret %s: %s", s.name, said(err))
}

func earlier(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// ownError is one that this package wrote, so it may be shown as it is.
type ownError string

func (e ownError) Error() string { return string(e) }

const errUnsettled = ownError("its value was replaced again and again while it was read")

// fetch reads both values. The current one is first: if the secret is replaced between the two,
// the one that was read is then the previous one, and this reads again. In the other order the
// function would have neither the new value nor a sign that there is one.
func (s *Source) fetch(ctx context.Context) (Values, error) {
	if s.read == nil {
		read, err := s.open()
		if err != nil {
			return Values{}, ownError(err.Error())
		}
		s.read = read
	}
	arn := os.Getenv(s.variable)
	if arn == "" {
		return Values{}, ownError("the environment variable " + s.variable + " is not set, and it has the secret's ARN")
	}
	if s.have {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, waitFor)
		defer cancel()
	}
	for range 3 {
		current, version, err := s.read(ctx, arn, Current)
		if err != nil {
			return Values{}, err
		}
		if current == "" {
			return Values{}, ownError("its value is not text, or is empty: set it with rdk-managed/pipeline/secret.sh")
		}
		previous, before, err := s.read(ctx, arn, Previous)
		switch {
		case notSet(err):
			return Values{Current: NewValue(current)}, nil
		case err != nil:
			return Values{}, err
		case before == version:
			continue
		case previous == "":
			return Values{Current: NewValue(current)}, nil
		}
		old := NewValue(previous)
		return Values{NewValue(current), &old}, nil
	}
	return Values{}, errUnsettled
}

// notSet says that the secret is there, and nothing in it has the label. AWS has the same code
// for a secret that is not there, so only the text tells them apart.
func notSet(err error) bool {
	api, ok := errors.AsType[smithy.APIError](err)
	return ok && api.ErrorCode() == "ResourceNotFoundException" && !strings.HasSuffix(strings.TrimSpace(api.ErrorMessage()), "the specified secret.")
}

// noAnswer says that AWS could not be reached, or could not say. Anything else is an answer: that
// the function may not read the secret, or that it is gone.
func noAnswer(err error) bool {
	if errors.As(err, new(ownError)) {
		return false
	}
	if api, ok := errors.AsType[smithy.APIError](err); ok {
		if _, busy := retry.DefaultThrottleErrorCodes[api.ErrorCode()]; busy {
			return true
		}
	}
	if response, ok := errors.AsType[*smithyhttp.ResponseError](err); ok {
		status := response.HTTPStatusCode()
		return status < 400 || status >= 500 || status == http.StatusTooManyRequests || status == http.StatusRequestTimeout
	}
	return !errors.As(err, new(smithy.APIError))
}

// said is what went wrong, without AWS's own text. A ResponseError has the request's id, which
// AWS's support asks for.
func said(err error) string {
	code, status, request := "", 0, ""
	if api, ok := errors.AsType[smithy.APIError](err); ok {
		code = api.ErrorCode()
	}
	if response, ok := errors.AsType[*smithyhttp.ResponseError](err); ok {
		status = response.HTTPStatusCode()
		if response.Response != nil {
			request = response.Response.Header.Get("X-Amzn-Requestid")
		}
	}
	hint := ""
	switch {
	case code == "AccessDeniedException":
		hint = ": the function's role does not allow it, or its permissions boundary does not"
	case code == "ResourceNotFoundException":
		hint = ": the secret is not there"
	case code == "InvalidRequestException":
		hint = ": perhaps the secret is being deleted"
	}
	if code == "" && status == 0 {
		return "secretsmanager:GetSecretValue: AWS could not be reached"
	}
	return fmt.Sprintf("secretsmanager:GetSecretValue: %s, status %d, request %s%s", code, status, request, hint)
}
