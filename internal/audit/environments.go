package audit

import (
	"fmt"
	"maps"
	"slices"

	"github.com/goccy/go-yaml"

	"github.com/jarrod-lowe/rdk/internal/kind/environment"
)

// Environment is one deployment file, and what it comes to.
type Environment struct {
	File         string            `json:"file"`
	Repository   string            `json:"repository"`
	RepositoryID string            `json:"repository_id"`
	OwnerID      string            `json:"owner_id"`
	StatePrefix  string            `json:"state_prefix"`
	StateProfile string            `json:"state_profile"`
	Accounts     map[string]string `json:"accounts"`
	Environments []Deployed        `json:"environments"`
	AsWritten    map[string]any    `json:"as_written"`
}

// Deployed is one environment of a deployment file.
type Deployed struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	AccountName string `json:"account_name"`
	Account     string `json:"account"`
	Region      string `json:"region"`
	// Reviewers have to approve a deployment to an environment of the type prod.
	Reviewers []string `json:"reviewers"`
	// AlarmTopic is where its alarms go, whichever file says so.
	AlarmTopic string `json:"alarm_topic,omitempty"`
	// Audit is where this report goes, and is left out if nowhere.
	Audit    *Audited        `json:"audit,omitempty"`
	DNSZones map[string]Zone `json:"dns_zones,omitempty"`
}

// Audited is what policies say of the audit in an environment.
type Audited struct {
	Address        any `json:"address"`
	WaitSeconds    any `json:"wait_seconds"`
	WhenUnanswered any `json:"when_unanswered"`
}

// Zone is what one DNS zone is in an environment.
type Zone struct {
	Type      string            `json:"type"`
	Domain    string            `json:"domain,omitempty"`
	ZoneID    string            `json:"zone_id,omitempty"`
	ReadRole  string            `json:"read_role,omitempty"`
	WriteRole string            `json:"write_role,omitempty"`
	Names     map[string]string `json:"names,omitempty"`
}

func (b *builder) environments() error {
	types := map[string]string{}
	for _, d := range b.project.Definitions {
		if d.Kind == "environment" {
			e := environment.FromAttrs(d.Attrs)
			types[e.Name] = e.Type
		}
	}
	for _, d := range b.project.Deployments {
		out := Environment{File: d.File, Repository: d.Path.String(), RepositoryID: d.RepositoryID, OwnerID: d.OwnerID,
			StatePrefix: d.StatePrefix, StateProfile: d.StateProfile, Accounts: d.Accounts, Environments: []Deployed{}, AsWritten: map[string]any{}}
		raw, err := b.store.ReadFile(d.File)
		if err != nil {
			return err
		}
		if err := yaml.Unmarshal(raw, &out.AsWritten); err != nil {
			return fmt.Errorf("%s: %w", d.File, err)
		}
		for _, name := range slices.Sorted(maps.Keys(d.Environments)) {
			e := d.Environments[name]
			one := Deployed{Name: name, Type: types[name], AccountName: e.AccountName, Account: e.Account, Region: e.Region, Reviewers: e.Reviewers, AlarmTopic: e.AlarmTopic}
			if says := b.project.Settings.Audit(one.Type); len(says.Address) > 0 {
				one.Audit = &Audited{Address: says.Address[0].Value, WaitSeconds: says.Wait[0].Value, WhenUnanswered: says.Unanswered[0].Value}
			}
			for zone, z := range e.DNSZones {
				if one.DNSZones == nil {
					one.DNSZones = map[string]Zone{}
				}
				one.DNSZones[zone] = Zone{Type: z.Type, Domain: z.Domain, ZoneID: z.ZoneID, ReadRole: z.ReadRole, WriteRole: z.WriteRole, Names: z.Names}
			}
			out.Environments = append(out.Environments, one)
		}
		b.report.Environments = append(b.report.Environments, out)
	}
	return nil
}
