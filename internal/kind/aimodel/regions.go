package aimodel

import (
	"strings"

	"github.com/jarrod-lowe/rdk/internal/kind/policy"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// global is how the IDs of profiles start with which AWS runs a call in any of its Regions.
const global = "global."

// DataHandled says that a model is in the Region that it is called in. With one of AWS's cross-Region profiles it is in
// others as well. Which ones, only AWS knows, so the module checks them (RegionInputs), but a global one is anywhere.
func (Kind) DataHandled(attrs map[string]any, _ schema.DataIn) schema.DataHandled {
	model, _ := attrs[modelField].(string)
	region, _ := attrs[regionField].(string)
	out := schema.DataHandled{Places: []schema.DataPlace{{Region: region, Field: regionField}}, OldestTLS: schema.TLS12, AtRest: schema.AtRestNothing}
	switch src, _ := sourceOf(model); {
	case strings.HasPrefix(model, global):
		out.Places = append(out.Places, schema.DataPlace{Worldwide: "goes to any Region in the world, as AWS chooses one for each call to a global profile", Field: modelField})
	case src == crossRegion:
		out.MorePlaces = true
	}
	return out
}

// RegionInputs is what the module compares the Regions of a cross-Region profile with. rdk apply has checked the others.
func (k Kind) RegionInputs(attrs map[string]any, rule schema.RegionRule) map[string]any {
	if !k.DataHandled(attrs, schema.DataIn{}).MorePlaces || rule.Level == policy.LevelIgnore && len(rule.Accepted) == 0 {
		return nil
	}
	none := func(list []string) []string { return append([]string{}, list...) } // [], and not null
	// The name is kind.InputRegions, whose package imports this one.
	return map[string]any{"regions": map[string]any{"allowed": none(rule.Allowed), "accepted": none(rule.Accepted), "level": rule.Level}}
}
