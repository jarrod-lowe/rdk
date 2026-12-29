package offer

import "testing"

func TestAddressKeyIsOneWord(t *testing.T) {
	if got := AddressKey("raw-email", "mailbox-url"); got != "raw_email_mailbox_url" {
		t.Errorf("key = %q", got)
	}
	if AddressKey("api-v1", "url") != AddressKey("api", "v1-url") {
		t.Error("the two have different keys, so nothing needs to look for equal ones")
	}
}

func TestRefToEntryRendersInsideTheExpression(t *testing.T) {
	v := RefToEntry("values", AddressInput("api", "url"))
	if got := v.Render(func(output, suffix string) string { return "${module.core." + output + "}" + suffix }); got != `${module.core.values["api/url"]}` {
		t.Errorf("rendered = %s", got)
	}
}

func TestPublishableIsEmptyWithNoValues(t *testing.T) {
	for name, c := range map[string]struct {
		p    Publishable
		want bool
	}{
		"nothing": {Publishable{}, true},
		"chosen":  {Publishable{Chosen: true}, false},
		"values":  {Publishable{Values: []PublishableValue{{Name: "url", Output: "invoke_url"}}}, false},
	} {
		if c.p.Empty() != c.want {
			t.Errorf("%s: Empty() = %v", name, !c.want)
		}
	}
}

func TestAPublishableValueCanBeAnEntry(t *testing.T) {
	for want, v := range map[string]PublishableValue{
		"issuer":               {Name: "issuer", Output: "issuer"},
		`client_ids["My_App"]`: {Name: "my-app-client-id", Output: "client_ids", Key: "My_App"},
	} {
		if got, suffix, ok := v.Ref().Ref(); !ok || got != want || suffix != "" {
			t.Errorf("%+v refers to %q", v, got)
		}
	}
}
