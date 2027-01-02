package encryptionkey

import (
	"fmt"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/perm"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// Input is the input of a store's module that receives the key: an object with its arn, so that Terraform knows in a plan that
// there is one before it knows which. Without one the store has a key of AWS's. OutputARN is the module's output with that ARN,
// for the policies of those that connect to the store. It is null without a key.
const (
	Input     = schema.EncryptionKey
	OutputARN = "encryption_key_arn"

	// inputOld and outputOld are the same for the keys that the store had before: a map of their ARNs by their names, so that
	// Terraform knows in a plan which there are.
	inputOld  = schema.OldEncryptionKeys
	outputOld = "old_encryption_key_arns"
)

// The actions that the use of a key takes.
const (
	Decrypt         = "kms:Decrypt"
	GenerateDataKey = "kms:GenerateDataKey"
)

// Of is the key that a store names, or "".
func Of(attrs map[string]any) string {
	key, _ := attrs[schema.EncryptionKey].(string)
	return key
}

// Old is the keys that a store had before, in the order of the alphabet.
func Old(attrs map[string]any) []string {
	names, _ := attrs[schema.OldEncryptionKeys].([]string)
	return slices.Sorted(slices.Values(names))
}

// CheckOld refuses a key that is the store's key and an old one too.
func CheckOld(attrs map[string]any) *schema.FieldError {
	names, _ := attrs[schema.OldEncryptionKeys].([]string)
	i := slices.Index(names, Of(attrs))
	if i < 0 {
		return nil
	}
	return &schema.FieldError{Code: diag.CodeKeyOldAndCurrent, Field: oldAt(i),
		Summary: fmt.Sprintf("%q is the %s too, and what is connected can read with that one already", names[i], schema.EncryptionKey),
		Hint:    fmt.Sprintf("remove it from %s, or name the new key in %s", schema.OldEncryptionKeys, schema.EncryptionKey)}
}

func oldAt(i int) string { return fmt.Sprintf("%s[%d]", schema.OldEncryptionKeys, i) }

// References is the store's references to its key and to those that it had before.
func References(attrs map[string]any) []offer.Reference {
	var out []offer.Reference
	if key := Of(attrs); key != "" {
		out = append(out, offer.Reference{Field: schema.EncryptionKey, Resource: key, Output: outputARN, Kind: Name, Purpose: "to encrypt its data with that key", Carries: offer.CarriesNoData})
	}
	old, _ := attrs[schema.OldEncryptionKeys].([]string)
	for i, key := range old {
		out = append(out, offer.Reference{Field: oldAt(i), Resource: key, Output: outputARN, Kind: Name, Purpose: "to read what it encrypted with that key before", Carries: offer.CarriesNoData})
	}
	return out
}

// Inputs is Input for the store's module, and the keys that it had before, or nothing.
func Inputs(attrs map[string]any) map[string]any { return inputs(attrs, outputARN) }

// BusInputs is the same for an event bus, which cannot be made before the key's policy lets EventBridge in.
func BusInputs(attrs map[string]any) map[string]any { return inputs(attrs, outputWithPolicy) }

// LogARN is a key's ARN for a log, which cannot have the key before its policy lets CloudWatch Logs in.
func LogARN(key string) string { return fmt.Sprintf("${module.%s.%s}", key, outputWithPolicy) }

// LogReference is the reference of a definition to the key of its log, at a field.
func LogReference(key, field string) offer.Reference {
	return offer.Reference{Field: field, Resource: key, Output: outputARN, Kind: Name, Purpose: "to encrypt its log with that key", Carries: offer.CarriesNoData}
}

func inputs(attrs map[string]any, output string) map[string]any {
	out, old := map[string]any{}, map[string]any{}
	if key := Of(attrs); key != "" {
		out[Input] = map[string]any{"arn": fmt.Sprintf("${module.%s.%s}", key, output)}
	}
	for _, key := range Old(attrs) {
		old[key] = fmt.Sprintf("${module.%s.%s}", key, outputARN)
	}
	if len(old) > 0 {
		out[inputOld] = old
	}
	return out
}

// Use is the statement that lets a role use the key of a store, or nothing if the store has none. It holds only for calls
// that the store's service makes for that role, so nobody can decrypt anything by themselves. service is as in the
// service's address, such as s3. Its Region is any, as the key works in no other than its own.
func Use(attrs map[string]any, service string, actions ...string) []offer.IdentityPolicy {
	if Of(attrs) == "" {
		return nil
	}
	return []offer.IdentityPolicy{through(service, actions, offer.RefTo(OutputARN, ""))}
}

func through(service string, actions []string, keys ...offer.Value) offer.IdentityPolicy {
	return offer.IdentityPolicy{
		Effect: "Allow", Actions: actions, Resources: keys,
		Condition: []perm.Operator{{Name: "StringLike", Keys: []perm.Key{{Name: "kms:ViaService", Values: []string{service + ".*.amazonaws.com"}}}}},
	}
}

// UseToRead is Use for who reads what the store holds, some of which may still need a key that it had before. With those a
// role can only decrypt. What only writes has no need of them.
func UseToRead(attrs map[string]any, service string, actions ...string) []offer.IdentityPolicy {
	out := Use(attrs, service, actions...)
	var old []offer.Value
	for _, key := range Old(attrs) {
		old = append(old, offer.RefToEntry(outputOld, key))
	}
	switch {
	case len(old) == 0:
	case len(out) > 0 && slices.Equal(actions, []string{Decrypt}): // one statement, as the credentials of a limit have little room
		out[0].Resources = append(out[0].Resources, old...)
	default:
		out = append(out, through(service, []string{Decrypt}, old...))
	}
	return out
}

// Pair gives the key's ARN to a function, or nothing. The credentials of a function's limits need it (DD-37), as they are
// made when the function runs.
func Pair(attrs map[string]any) []offer.Effect {
	if Of(attrs) == "" {
		return nil
	}
	return []offer.Effect{offer.Pair(OutputARN, offer.RefTo(OutputARN, ""), arnLength())}
}

// PairsToRead is Pair, and the same for each key that the store had before.
func PairsToRead(attrs map[string]any) []offer.Effect {
	out := Pair(attrs)
	for i, key := range Old(attrs) {
		out = append(out, offer.Pair(fmt.Sprintf("old_encryption_key_%d_arn", i+1), offer.RefToEntry(outputOld, key), arnLength()))
	}
	return out
}

func arnLength() offer.Length {
	const (
		shortest = len("arn:aws:kms:us-east-1:123456789012:key/12345678-1234-1234-1234-123456789012")
		longest  = len("arn:aws-us-gov:kms::123456789012:key/12345678-1234-1234-1234-123456789012") + naming.MaxRegionLength
	)
	return offer.Between(shortest, longest)
}

// KeyIn is the ARN of the key in a statement of Use, for a consumer whose module writes its role's policy itself.
func KeyIn(p offer.RenderedPolicy) (arn string, ok bool) {
	if len(p.Resources) != 1 || slices.ContainsFunc(p.Actions, func(a string) bool { return !strings.HasPrefix(a, "kms:") }) {
		return "", false
	}
	return p.Resources[0], true
}
