package openapi

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// Rule is the group of rules that a problem is against. It is there so that whoever
// reports the problem can give each group a documented code, without reading the text.
type Rule string

const (
	// RuleSyntax is for a file that is not one readable YAML or JSON document.
	RuleSyntax Rule = "syntax"
	// RuleStructure is for a document that is not what the OpenAPI Specification says.
	RuleStructure Rule = "structure"
	// RuleReference is for a $ref that leads nowhere, or out of the document.
	RuleReference Rule = "reference"
	// RuleExtension is for an x-rdk-* or x-amazon-* key that is unknown or misplaced.
	RuleExtension Rule = "extension"
	// RuleFunction is for a call that names no function, or a wrong one.
	RuleFunction Rule = "function"
	// RuleSecurity is for a call that could be open to anyone, or has a check that rdk
	// does not know.
	RuleSecurity Rule = "security"
	// RuleToken is for a call with a login token that does not say exactly which token.
	RuleToken Rule = "token"
	// RuleCallers is for a function whose calls have several kinds of caller.
	RuleCallers Rule = "callers"
	// RulePath is for a path that an AWS HTTP API cannot have.
	RulePath Rule = "path"
	// RuleReserved is for a call where every API answers with its own document.
	RuleReserved Rule = "reserved"
	// RuleCanary is for a path that AWS's own address leads to the API's second stage.
	RuleCanary Rule = "canary"
	// RuleOperation is for the calls themselves: their methods, ids and number.
	RuleOperation Rule = "operation"
	// RuleUnsupported is for OpenAPI that is right, but that rdk cannot check or make a
	// Go type for. It is refused, since a rule that is skipped looks like one that is kept.
	RuleUnsupported Rule = "unsupported"
	// RuleName is for names that become the same name in Go, or none. An operationId also has to
	// be one of its own in the document that the API publishes.
	RuleName Rule = "name"
	// RuleNotYet is for what is designed and not built.
	RuleNotYet Rule = "not yet"
)

// Problem is one thing that is wrong with a document.
type Problem struct {
	Rule    Rule
	File    string
	Line    int    // from 1; 0 if it is not known
	Field   string // the place in the document, such as paths["/threads"].get.security
	Summary string // what is wrong
	Hint    string // how to correct it
}

// String is the problem on one line, with the hint.
func (p Problem) String() string {
	var b strings.Builder
	b.WriteString(p.File)
	if p.Line > 0 {
		b.WriteString(fmt.Sprintf(":%d", p.Line))
	}
	b.WriteString(": ")
	if p.Field != "" {
		b.WriteString(p.Field + ": ")
	}
	b.WriteString(p.Summary)
	if p.Hint != "" {
		b.WriteString(" (" + p.Hint + ")")
	}
	return b.String()
}

// Problems is everything that is wrong with a document, in the order of its lines. It is
// the error that Parse returns.
type Problems []Problem

func (p Problems) Error() string {
	lines := make([]string, len(p))
	for i, problem := range p {
		lines[i] = problem.String()
	}
	return strings.Join(lines, "\n")
}

// Sorted is the problems by line, each once.
func (p Problems) Sorted() Problems {
	out := slices.Clone(p)
	slices.SortStableFunc(out, func(a, b Problem) int {
		return cmp.Or(cmp.Compare(a.File, b.File), cmp.Compare(a.Line, b.Line), cmp.Compare(a.Field, b.Field), cmp.Compare(a.Summary, b.Summary))
	})
	return slices.Compact(out)
}
