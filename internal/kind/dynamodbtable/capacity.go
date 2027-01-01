package dynamodbtable

import (
	"fmt"
	"math"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

const (
	// capacityField is what a definition calls it, so that it is plain that a policy
	// decides. The policy itself has it under capacityBlock.
	capacityField = capacityBlock + schema.PolicySuffix
	capacityBlock = "capacity"

	mode          = "mode"
	maxReadUnits  = "max_read_units"
	maxWriteUnits = "max_write_units"
	readUnits     = "read_units"
	writeUnits    = "write_units"

	onDemand    = "on-demand"
	provisioned = "provisioned"

	// unlimited is the word for no ceiling of the table's own.
	unlimited = "unlimited"

	// rdk's own values. They are also the defaults in the module's variables.tf, which has
	// them for a table that no policy says anything of. A test compares the two. The
	// ceilings are what a new table can sustain:
	// https://docs.aws.amazon.com/amazondynamodb/latest/developerguide/on-demand-capacity-mode.html
	defaultMode          = onDemand
	defaultMaxReadUnits  = 12000
	defaultMaxWriteUnits = 4000
	defaultProtection    = true
)

var one, maxUnits = 1, math.MaxInt32

// capacity is what an entry under `capacity` in a policy can set. Each level is only for one
// of the modes. AWS has quotas of its own for them, which an account can have raised, so
// rdk does not check them.
var capacity = []schema.Field{
	{Name: mode, Type: schema.StringType, LessSafe: schema.NoneLessSafe, Choices: []string{onDemand, provisioned}, RdkDefault: defaultMode,
		Description: "How the table is charged for: on-demand, by what is read and written, or provisioned, for a level that you choose, all the time, whether it is used or not.",
		Example:     onDemand},
	{Name: maxReadUnits, Type: schema.IntType, LessSafe: schema.LessSafeIf("capacity-unlimited", unlimited), Min: &one, Max: &maxUnits, Words: []string{unlimited}, RdkDefault: defaultMaxReadUnits,
		When:        &schema.When{Setting: mode, Is: onDemand},
		Description: "The most that an on-demand table reads, in read units a second, or unlimited, which leaves only AWS's own quota. Only one of the two ceilings can be unlimited. DynamoDB keeps to it as well as it can, and refuses what is over it.",
		Example:     "1000"},
	{Name: maxWriteUnits, Type: schema.IntType, LessSafe: schema.LessSafeIf("capacity-unlimited", unlimited), Min: &one, Max: &maxUnits, Words: []string{unlimited}, RdkDefault: defaultMaxWriteUnits,
		When:        &schema.When{Setting: mode, Is: onDemand},
		Description: "The same for what it writes, in write units a second.",
		Example:     "500"},
	{Name: readUnits, Type: schema.IntType, LessSafe: schema.NoneLessSafe, Required: true, Min: &one, Max: &maxUnits,
		When:        &schema.When{Setting: mode, Is: provisioned},
		Description: "The level for reads of a provisioned table, in read units a second. It is charged for all the time.",
		Example:     "20"},
	{Name: writeUnits, Type: schema.IntType, LessSafe: schema.NoneLessSafe, Required: true, Min: &one, Max: &maxUnits,
		When:        &schema.When{Setting: mode, Is: provisioned},
		Description: "The same for writes, in write units a second.",
		Example:     "10"},
}

// CheckSettings refuses a table with no ceiling at all. It also warns of one that is charged
// for all the time, used or not, as a policy that someone else wrote can bring that about.
func (Kind) CheckSettings(_ map[string]any, in []schema.Settings) []schema.FieldError {
	return append(noCeiling(in), chargedAllTheTime(in)...)
}

// noCeiling refuses `unlimited` for both. AWS then says nothing of ceilings, which the
// provider takes for a difference, so every plan would show a change that does nothing.
// AWS refuses a number over the account's quota, so none can stand for it.
func noCeiling(in []schema.Settings) []schema.FieldError {
	for _, s := range in {
		read, _ := s.Get(capacityBlock, maxReadUnits)
		write, _ := s.Get(capacityBlock, maxWriteUnits)
		if read != unlimited || write != unlimited {
			continue
		}
		// One error for the table: the next environment would repeat it.
		origin := s.Origins[schema.SettingName(capacityBlock, maxReadUnits)]
		return []schema.FieldError{{Code: diag.CodeTableNoCeiling, Field: capacityField,
			Summary: fmt.Sprintf("both ceilings of this table are %s %s (%q in %s), and every plan would then show a change that does nothing", unlimited, s.Where, origin.Entry, origin.File),
			Hint:    fmt.Sprintf("give %s or %s a number. AWS's own quota for a table does the same as %s: 40000, unless your account's is another", maxReadUnits, maxWriteUnits, unlimited)}}
	}
	return nil
}

func chargedAllTheTime(in []schema.Settings) []schema.FieldError {
	var levels []string
	var origin schema.Origin
	for _, s := range in {
		if is, _ := s.Get(capacityBlock, mode); is != provisioned {
			continue
		}
		read, _ := s.Get(capacityBlock, readUnits)
		write, _ := s.Get(capacityBlock, writeUnits)
		origin = s.Origins[schema.SettingName(capacityBlock, mode)]
		levels = append(levels, fmt.Sprintf("%v read units and %v write units %s (%q in %s)", read, write, s.Where, origin.Entry, origin.File))
	}
	if len(levels) == 0 {
		return nil
	}
	return []schema.FieldError{{Code: diag.CodeTableProvisioned, Field: capacityField,
		Summary: "AWS charges for this table all the time, used or not: " + strings.Join(levels, ", and "),
		Hint:    fmt.Sprintf("if that is not what you want, set %s to %s in the policy", mode, onDemand)}}
}
