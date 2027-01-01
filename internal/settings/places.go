package settings

import (
	"github.com/jarrod-lowe/rdk/internal/kind/policy"
)

// Place is where a policy says that alarms go (DD-85), in environments of one type.
type Place struct {
	// Topic is the name of an SNS topic in the environment's region. It is empty only if no policy has the
	// place that a default names, or the place has none for the type, and Resolve has said so.
	Topic string
	// Account is the number of the account with the topic, or empty for the environment's own.
	Account string
	Source  Source // of the topic
}

// AlarmPlaces is every place that a default names for environments of one type. The first holds: the
// repository's own comes before a shared one.
func (t Table) AlarmPlaces(typ string) []Place {
	field := policy.PlaceField().EntryBlock()
	var out []Place
	for _, chosen := range t.rules.defaultsOf([]string{policy.Alarms}, field, typ) {
		name, _ := chosen.Value.(string)
		e := t.rules.entries[policy.Alarms][field][name]
		topic, _ := e.settings[policy.PlaceTopic].in(typ)
		account, _ := e.settings[policy.PlaceAccount].in(typ)
		p := Place{Source: topic.Source}
		p.Topic, _ = topic.Value.(string)
		p.Account, _ = account.Value.(string)
		p.Source.Chosen, p.Source.ChosenShared = chosen.Source.File, chosen.Source.Shared
		out = append(out, p)
	}
	return out
}

// AlarmsSend is whether alarms send messages in environments of one type. It is the same for every alarm
// of the project.
func (t Table) AlarmsSend(typ string) bool {
	send := policy.SendField()
	value := send.RdkDefault
	if says := t.rules.defaultsOf([]string{policy.Alarms}, send.Name, typ); len(says) > 0 {
		value = says[0].Value
	}
	sends, _ := value.(bool)
	return sends
}
