// Package step is the managed half of a function that the steps of step functions call. It calls the method
// of the step whose turn it is. rdk copies this package, byte for byte, into rdk-managed/ on every apply, so
// edits made there are lost; it is also a real package in rdk's own module so that it is compiled and unit
// tested here.
//
// One rule holds in it: a step that was not done for certain has to look like a failure to Step Functions,
// which then tries it again. So it returns every error as it is, and lets a panic go on.
package step

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
)

// ErrNotImplemented is what a method returns that is not written yet, so that the step fails.
var ErrNotImplemented = errors.New("not implemented")

// Token is what the answer to a step that waits is sent with. Whoever has it, and may answer steps at all, can
// answer in someone's name. So treat it as a secret: pass it on only to who has to answer, such as in a link,
// and never log it.
type Token string

// LogValue keeps a token that is logged by mistake out of the log.
func (Token) LogValue() slog.Value { return slog.StringValue("(a token)") }

// Call is what a step gives the function. rdk's module for the step function writes it.
type Call struct {
	// StepFunction is the name of the definition, and Step that of the step in its file.
	StepFunction string `json:"step_function"`
	Step         string `json:"step"`
	// Method is that of the Handler which the step had when the job started.
	Method string          `json:"method"`
	Input  json.RawMessage `json:"input"`
	Token  Token           `json:"token"`
}

// Result is what the function answers: the step's result as JSON. For a step that waits, it is null, and AWS
// throws it away.
type Result struct{ json.RawMessage }

// Route is the way to the user's method for one step. To and Waiting make one.
type Route func(ctx context.Context, call Call) (Result, error)

// To is for a step whose method returns the step's result.
func To[In, Out any](method func(ctx context.Context, input In) (Out, error)) Route {
	return func(ctx context.Context, call Call) (Result, error) {
		var in In
		if err := decode(call, &in); err != nil {
			return Result{}, err
		}
		out, err := method(ctx, in)
		if err != nil {
			return Result{}, err
		}
		return encode(call, out)
	}
}

func encode(call Call, out any) (Result, error) {
	b, err := json.Marshal(out)
	if err != nil {
		return Result{}, fmt.Errorf("the result of the step %q cannot be written as JSON: its type is %T", call.Step, out)
	}
	return Result{b}, nil
}

// Waiting is for a step that waits for an answer, which someone sends later with the token.
func Waiting[In any](method func(ctx context.Context, input In, token Token) error) Route {
	return func(ctx context.Context, call Call) (Result, error) {
		if call.Token == "" {
			return Result{}, fmt.Errorf("the step %q waits for an answer, and gave no token", call.Step)
		}
		var in In
		if err := decode(call, &in); err != nil {
			return Result{}, err
		}
		return Result{json.RawMessage("null")}, method(ctx, in, call.Token)
	}
}

// decode reads what a step gives into to, a pointer. The error never has anything of it, which encoding/json's own do.
func decode(call Call, to any) error {
	if len(call.Input) == 0 || string(bytes.TrimSpace(call.Input)) == "null" {
		return fmt.Errorf("the step %q gives the function nothing: its input is null", call.Step)
	}
	if err := json.Unmarshal(call.Input, to); err != nil {
		why := "a type in it refused a value"
		var typ *json.UnmarshalTypeError
		if errors.As(err, &typ) && typ.Type != nil {
			why = "a value does not fit the type " + typ.Type.String()
			if typ.Struct != "" {
				why += " of a field of " + typ.Struct
			}
		}
		return fmt.Errorf("what the step %q gives the function is not what the type %s says: %s", call.Step, reflect.TypeOf(to).Elem(), why)
	}
	return nil
}

// Dispatcher calls the method for each step.
type Dispatcher struct {
	handler any
	routes  map[string]map[string]Route
}

// New is for the generated code, which has a route for each step, by the names of the step function and the step.
// handler is the user's Handler, which can have methods for older steps too.
func New(handler any, routes map[string]map[string]Route) (*Dispatcher, error) {
	if len(routes) == 0 {
		return nil, errors.New("step: there is no step")
	}
	for name, steps := range routes {
		for step, route := range steps {
			if route == nil {
				return nil, fmt.Errorf("step: %q of %q has no method", step, name)
			}
		}
	}
	return &Dispatcher{handler, routes}, nil
}

var (
	contextType = reflect.TypeFor[context.Context]()
	errorType   = reflect.TypeFor[error]()
	tokenType   = reflect.TypeFor[Token]()
)

// older is the way to a method for a step that is no longer in the file, if the handler has it still.
func older(handler any, name string) (Route, bool) {
	if handler == nil || name == "" {
		return nil, false
	}
	m := reflect.ValueOf(handler).MethodByName(name)
	if !m.IsValid() {
		return nil, false
	}
	t := m.Type()
	waits := t.NumIn() == 3 && t.In(2) == tokenType && t.NumOut() == 1
	if t.IsVariadic() || !waits && (t.NumIn() != 2 || t.NumOut() != 2) || t.In(0) != contextType || t.Out(t.NumOut()-1) != errorType {
		return nil, false
	}
	return func(ctx context.Context, call Call) (Result, error) {
		in := reflect.New(t.In(1))
		if err := decode(call, in.Interface()); err != nil {
			return Result{}, err
		}
		given := []reflect.Value{reflect.ValueOf(ctx), in.Elem()}
		if waits {
			given = append(given, reflect.ValueOf(call.Token))
		}
		out := m.Call(given)
		if err, _ := out[len(out)-1].Interface().(error); err != nil {
			return Result{}, err
		}
		if waits {
			return Result{json.RawMessage("null")}, nil
		}
		return encode(call, out[0].Interface())
	}, true
}

// Handle does one step.
func (d *Dispatcher) Handle(ctx context.Context, call Call) (Result, error) {
	if call.StepFunction == "" || call.Step == "" {
		return Result{}, errors.New("the input names no step: only a step function can call this function")
	}
	route, ok := d.routes[call.StepFunction][call.Step]
	if !ok { // a job keeps the steps that it started with, and the user can have kept the method
		route, ok = older(d.handler, call.Method)
	}
	if !ok {
		return Result{}, fmt.Errorf("this function has no method for the step %q of the step function %q, which a job from before it was removed or renamed still has: to let such a job go on, put the method back", call.Step, call.StepFunction)
	}
	slog.InfoContext(ctx, "a step calls the function", "step_function", call.StepFunction, "step", call.Step)
	return route(ctx, call)
}
