package aimodel_test

import (
	"testing"

	"github.com/jarrod-lowe/rdk/internal/deployment"
	"github.com/jarrod-lowe/rdk/internal/kind/aimodel"
)

// A Region is written the same way wherever it is.
func TestTheRegionIsAsInADeploymentFile(t *testing.T) {
	environments, _ := deployment.Schema().Field("environments")
	here, _ := aimodel.New().Schema().Field("region")
	for _, f := range environments.Item.Fields {
		if f.Name == "region" {
			if f.Pattern != here.Pattern || f.MaxLen != here.MaxLen {
				t.Errorf("a deployment takes %s, and a model %s", f.Pattern, here.Pattern)
			}
			return
		}
	}
	t.Error("a deployment has no region")
}
