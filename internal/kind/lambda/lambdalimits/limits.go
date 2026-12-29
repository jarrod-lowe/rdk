// Package lambdalimits gives a Lambda's handler AWS credentials that can do only what the
// current caller may do. The function's role stays as wide as all its callers together
// need, and AWS STS narrows its credentials to one caller, with a policy that the caller's
// values are filled in to.
//
// The function's own credentials are out of reach of the user's code. Package launch, which
// is a program of its own, starts the function without them, and passes them to this package.
// The generated main calls TakeCredentials before anything else, and then New. This package
// has no way to give them away: that is on purpose, so do not add one.
//
// rdk copies this package, byte for byte, into rdk-managed/, so edits made there are lost.
// It is also a real package in rdk's own module, so that it is compiled and tested here.
package lambdalimits

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sts"
)

// ErrRefused says that the caller has no value that the limit can use. Every other error is
// a failure of AWS or of the function. An HTTP caller should get a 403 for the first, and a
// 500 for the others.
var ErrRefused = errors.New("the caller is refused")

// Limit says what a caller may do.
type Limit struct {
	// Name is what errors call the limit.
	Name string
	// Policy is an IAM policy, in JSON, with placeholders in its texts:
	//
	//   - ${name} is the caller's value of that name, from Values.
	//   - ${env:NAME} is an environment variable, such as the ARN of a connection. It is
	//     read once, by New.
	//
	// IAM's own policy variables, such as ${aws:userid}, cannot be used.
	//
	// What is directly before and after a ${name} separates it from the rest, so a value
	// that holds one of those characters is refused. They cannot be a wildcard, a letter, a
	// digit or another placeholder: with those, one caller could reach what is another's.
	Policy string
	// Values are the values of the caller. Each has to be in the policy.
	Values []Value
}

// Limiter makes the credentials of each caller, for one limit.
type Limiter[In any] struct {
	// A pointer, as a print of a Limiter then shows only an address.
	limiter *limiter
}

// New checks the limit, for a handler with the input In. Call it once, after TakeCredentials.
func New[In any](limit Limit) (*Limiter[In], error) {
	return newLimiter[In](limit, hidden.Load())
}

// newLimiter is New with the credentials given. The tests also give it another STS.
func newLimiter[In any](limit Limit, own *aws.Credentials, options ...func(*sts.Options)) (*Limiter[In], error) {
	if limit.Name == "" {
		return nil, errors.New("a limit has no name")
	}
	fail := func(err error) (*Limiter[In], error) { return nil, fmt.Errorf("limit %q: %w", limit.Name, err) }
	if own == nil {
		return fail(errors.New("there are no credentials: main has to call TakeCredentials first"))
	}
	region := os.Getenv("AWS_REGION")
	if region == "" {
		return fail(errors.New("AWS_REGION is not set"))
	}
	policy, err := parsePolicy(limit.Policy, limit.Values)
	if err != nil {
		return fail(err)
	}
	for _, v := range limit.Values {
		if err := v.source.check(reflect.TypeFor[In]()); err != nil {
			return fail(fmt.Errorf("value %q: %w", v.name, err))
		}
	}
	return &Limiter[In]{&limiter{
		name: limit.Name, values: limit.Values, policy: policy,
		cache: newCache(region, *own, options),
	}}, nil
}

// Config returns a config for AWS clients whose only credentials are those of the caller of
// in. Use it for this invocation only: another has another caller. The error is ErrRefused
// if the caller has no value that can be used.
func (l *Limiter[In]) Config(ctx context.Context, in In) (aws.Config, error) {
	cfg, err := l.limiter.resolve(ctx, in)
	if err != nil {
		return aws.Config{}, fmt.Errorf("limit %q: %w", l.limiter.name, err)
	}
	return cfg, nil
}

type limiter struct {
	name   string
	values []Value
	policy *policy
	*cache
}

func (l *limiter) resolve(ctx context.Context, in any) (aws.Config, error) {
	values := make([]string, len(l.values))
	for i, v := range l.values {
		text, err := v.source.read(ctx, in)
		if err == nil {
			err = l.policy.check(i, text)
		}
		if err != nil {
			return aws.Config{}, fmt.Errorf("value %q: %w", v.name, err)
		}
		values[i] = text
	}
	policy, err := l.policy.fill(values)
	if err != nil {
		return aws.Config{}, err
	}
	// JSON, as with only a separator two callers' values could make one key.
	key, err := json.Marshal(values)
	if err != nil {
		return aws.Config{}, errors.New("the values cannot be a key")
	}
	return l.config(ctx, string(key), policy)
}

// refused is an ErrRefused with the reason. The reason must not hold the value.
func refused(reason string) error { return fmt.Errorf("%w: %s", ErrRefused, reason) }
