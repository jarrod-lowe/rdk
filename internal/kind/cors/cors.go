// Package cors is what the kinds that web pages elsewhere can use have in common (DD-57): the
// field that lists those pages, and what is wrong with an entry. It is not a kind.
package cors

import (
	"fmt"
	"maps"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind/webaddress"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

const (
	// Field is the name of the field, and of the module's input.
	Field = "cors_origins"

	// MaxAgeSeconds is how long a browser remembers the answer to its check before a call: 2
	// hours, the most that Chrome allows. Each module has the number itself, and a test of the
	// kind compares it with this one.
	MaxAgeSeconds = 7200

	// maxOrigins is the most entries in one list.
	maxOrigins = 20

	// maxOrigin is https://, the longest name of a host (253), and a port.
	maxOrigin = 8 + 253 + 6
)

// OriginsField is cors_origins. what says what a page can do with it, after "The web pages that
// may", such as "upload and read the bucket's files with a signed link".
func OriginsField(what string) schema.Field {
	return schema.Field{Name: Field, Type: schema.ListType, LessSafe: schema.NoneLessSafe, ByType: true, Unique: true, MaxItems: maxOrigins,
		Item: &schema.Field{Type: schema.StringType, MaxLen: maxOrigin, Description: "One origin.", Example: "https://app.example.com"},
		Description: "The web pages that may " + what + ". Each is what a browser sends as the page's origin: https://, the host, and the port if there is one, with nothing after it. " +
			"http is only for a page on the developer's own computer, which cannot be in a list for prod. One list, or a list for each type of environment. " +
			"An empty list, or none, is for no page. It controls browsers only: other programs ignore it.",
		Example: `{ dev: [https://app.test.example.com, "http://localhost:5173"], prod: [https://app.example.com] }`,
	}
}

const (
	hintOrigin = "write what a browser sends for the page, such as https://app.example.com, or http://localhost:5173 for a page on the developer's own computer"
	hintHost   = "write the host in lowercase letters, digits, dots and dashes, as a browser sends it. It writes a name with other letters in another way, which starts with xn--"
	hintSecure = "use https. http is only for localhost, 127.0.0.1 and [::1]"
)

// wrongOrigin is why no browser sends an origin, or why it cannot be listed, and what to do.
// Both are empty if nothing is wrong. S3 and API Gateway compare origins letter by letter, so any other
// way to write one would never match, and nothing would say so.
func wrongOrigin(origin string) (why, hint string) {
	switch {
	case strings.ContainsFunc(origin, func(r rune) bool { return unicode.IsSpace(r) || !unicode.IsPrint(r) }):
		return "has a space or a character that cannot be seen", hintOrigin
	case strings.Contains(origin, `\`):
		return `has a \`, hintOrigin
	case origin == "null":
		return "is what a browser sends for a page with no address of its own, such as a file on a disk, and anyone can make one", "open the page from an address, such as http://localhost:5173, and list that"
	case strings.Contains(origin, "*"):
		return "has a *, which would let in pages that nobody listed", "list each origin"
	}
	u, err := url.Parse(origin)
	switch {
	case err != nil:
		return "is not an address that a browser can open", hintOrigin
	case (u.Scheme != "https" && u.Scheme != "http") || u.Opaque != "" || !strings.Contains(origin, "://"):
		return "does not start with https://", hintOrigin
	case u.Hostname() == "":
		return "has no host", hintOrigin
	}
	write := func(host string) string { return "write " + u.Scheme + "://" + strings.ToLower(host) }
	switch {
	case u.User != nil:
		return "has a user name before the host", write(u.Host)
	case strings.Contains(origin, "#"):
		return "has a part after #", write(u.Host)
	case strings.Contains(origin, "?"):
		return "has a query, after the ?", write(u.Host)
	case u.Path == "/":
		return "has a slash at the end", write(u.Host)
	case u.Path != "":
		return "has a path, and an origin is for all pages of a host", write(u.Host)
	case strings.ToLower(origin) != origin:
		return "has capitals, and a browser sends small letters", write(u.Host)
	case !webaddress.GoodHost(u) || !goodNumbers(u.Hostname()):
		return "has a host that a browser would write in another way, or not take", hintHost
	case !webaddress.GoodPort(u):
		return "has a port that is not a number from 1 to 65535", hintOrigin
	}
	bare := strings.TrimSuffix(u.Host, ":"+u.Port())
	switch port := u.Port(); {
	case strings.HasPrefix(port, "0"):
		return "has a port that starts with 0", write(bare + ":" + strings.TrimLeft(port, "0"))
	case port == map[string]string{"https": "443", "http": "80"}[u.Scheme]:
		return "has the port that " + u.Scheme + " always uses, which a browser leaves out", write(bare)
	case u.Scheme == "http" && !webaddress.TakesHTTP(u.Hostname()):
		return "is http, for another computer than the developer's own", hintSecure
	}
	return "", ""
}

// goodNumbers reports whether a host that a browser reads as an IPv4 address, as its last part
// is a number, is written as the browser writes it: it makes 127.0.0.1 of 127.1.
func goodNumbers(host string) bool {
	last := host[strings.LastIndex(host, ".")+1:]
	if strings.Contains(host, ":") { // IPv6
		return true
	}
	if strings.Trim(last, "0123456789") != "" {
		if _, err := strconv.ParseUint(last, 0, 64); err != nil {
			return true
		}
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.String() == host
}

// list is one of the lists in the field, and its name in a message.
type list struct {
	field, typ string // typ is empty for one that is not by type
	origins    []string
}

// lists is every list that a definition has.
func lists(attrs map[string]any) []list {
	byType, ok := attrs[Field].(schema.ByType)
	if !ok {
		origins, _ := attrs[Field].([]string)
		return []list{{field: Field, origins: origins}}
	}
	var out []list
	for _, typ := range slices.Sorted(maps.Keys(byType)) {
		origins, _ := byType[typ].([]string)
		out = append(out, list{schema.SettingName(Field, typ), typ, origins})
	}
	return out
}

func refuse(l list, i int, why, hint string) schema.FieldError {
	return schema.FieldError{Code: diag.CodeCORSOrigin, Field: fmt.Sprintf("%s[%d]", l.field, i),
		Summary: fmt.Sprintf("the origin %q %s", l.origins[i], why), Hint: hint}
}

// Validate checks each origin, for a kind's schema.Kind.Validate hook. A list that names
// prod is held to prod's rule here. CheckProd has the rest of that.
func Validate(attrs map[string]any) *schema.FieldError {
	for _, l := range lists(attrs) {
		for i, origin := range l.origins {
			why, hint := wrongOrigin(origin)
			if why == "" && l.typ == naming.TypeProd && ownComputer(origin) {
				why, hint = "is of the developer's own computer, and the list is for prod", "list it for dev or stage only"
			}
			if why != "" {
				fe := refuse(l, i, why, hint)
				return &fe
			}
		}
	}
	return nil
}

// CheckProd refuses an origin of the developer's own computer in a list that names no type of
// environment, if it reaches one of the type prod. Only where the environments are known
// can that be told, so it is for a kind's CheckSettings.
func CheckProd(attrs map[string]any, in []schema.Settings) []schema.FieldError {
	var where []string
	for _, s := range in {
		if s.Type == naming.TypeProd {
			where = append(where, s.Where)
		}
	}
	byType, _ := attrs[Field].(schema.ByType)
	if _, own := byType[naming.TypeProd]; own || len(where) == 0 {
		return nil
	}
	var out []schema.FieldError
	for _, l := range lists(attrs) {
		if l.typ != "" && l.typ != schema.DefaultType {
			continue
		}
		for i, origin := range l.origins {
			if ownComputer(origin) {
				out = append(out, refuse(l, i, fmt.Sprintf("is of the developer's own computer, and it would also be let in %s, of the type prod", strings.Join(where, " and ")),
					fmt.Sprintf("give prod a list of its own, such as %s: { default: [%q], prod: [https://app.example.com] }", Field, origin)))
			}
		}
	}
	return out
}

func ownComputer(origin string) bool {
	u, err := url.Parse(origin)
	return err == nil && webaddress.ThisComputer(u.Hostname())
}

// Chosen checks the value that a kind's ModuleCall gets, which it gives to its module as it is: a list,
// or a reference to one. The lists by type of environment are rdk's to choose from (schema.Field.ByType).
func Chosen(kind string, v any) error {
	if _, byType := v.(schema.ByType); byType {
		return fmt.Errorf("%s: %s is by type of environment, and rdk has not chosen", kind, Field)
	}
	return nil
}
