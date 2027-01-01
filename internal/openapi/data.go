package openapi

import (
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/reasons"
)

const dataHint = "write " + dataKey + ": <classification>, and if it is lower than what the sender is prepared for, " + loweredKey + " with the sender's and " + reasonKey + " with why"

// data is which data a call says that it carries, or nil (DD-78). Whether the names are right is for whoever knows the
// project's classifications.
func (r *reader) data(op *node) *DataStatement {
	if r.published {
		return nil
	}
	class, reason, lowered := op.get(dataKey), op.get(reasonKey), op.get(loweredKey)
	if class == nil {
		for _, n := range []*node{reason, lowered} {
			if n != nil {
				r.reportOnce(n, RuleExtension, n.key+" says nothing without "+dataKey, dataHint)
			}
		}
		return nil
	}
	name := func(n *node) string {
		if !n.is(stringNode) || !definitionName.MatchString(n.text) {
			r.reportOnce(n, RuleExtension, "this is not the name of a data classification", "write one of the names under classifications in a policy/data-classification")
			return ""
		}
		return n.text
	}
	out := &DataStatement{Class: name(class), At: place(class)}
	switch {
	case lowered == nil:
	case lowered.is(listNode):
		if len(lowered.items) == 0 {
			r.reportOnce(lowered, RuleExtension, "the list is empty", "name the sender's classification, or remove it")
		}
		for _, item := range lowered.items {
			from := name(item)
			if from != "" && slices.Contains(out.LoweredFrom, from) {
				r.reportOnce(item, RuleExtension, from+" is in the list twice", "keep one")
			}
			out.LoweredFrom = append(out.LoweredFrom, from)
		}
	default:
		out.LoweredFrom = []string{name(lowered)}
	}
	if reason != nil {
		out.Reason = strings.TrimSpace(reason.text)
		const hint = "say why the data here is of this classification: the generated README shows it to whoever reviews the project"
		switch problems := reasons.Check(reason.text); {
		case !reason.is(stringNode):
			r.reportOnce(reason, RuleExtension, reasonKey+" has to be text", hint)
		case len(problems) > 0:
			r.reportOnce(reason, RuleExtension, reasonKey+" "+problems[0].Text, hint)
		case reasons.Hidden(out.Reason):
			r.reportOnce(reason, RuleExtension, reasonKey+" must be one line with no control, invisible or bidirectional character", "write it again on one line")
		}
	}
	return out
}
