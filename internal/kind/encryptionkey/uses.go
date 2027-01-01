package encryptionkey

import (
	"fmt"
	"slices"
	"strings"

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

// References is the store's reference to its key, or none.
func References(attrs map[string]any) []offer.Reference {
	key := Of(attrs)
	if key == "" {
		return nil
	}
	return []offer.Reference{{Field: schema.EncryptionKey, Resource: key, Output: outputARN, Kind: Name, Purpose: "to encrypt its data with that key", Carries: offer.CarriesNoData}}
}

// Inputs is Input for the store's module, or nothing.
func Inputs(attrs map[string]any) map[string]any { return inputs(attrs, outputARN) }

// BusInputs is the same for an event bus, which cannot be made before the key's policy lets EventBridge in.
func BusInputs(attrs map[string]any) map[string]any { return inputs(attrs, outputForBuses) }

func inputs(attrs map[string]any, output string) map[string]any {
	key := Of(attrs)
	if key == "" {
		return nil
	}
	return map[string]any{Input: map[string]any{"arn": fmt.Sprintf("${module.%s.%s}", key, output)}}
}

// Use is the statement that lets a role use the key of a store, or nothing if the store has none. It holds only for calls
// that the store's service makes for that role, so nobody can decrypt anything by themselves. service is as in the
// service's address, such as s3. Its Region is any, as the key works in no other than its own.
func Use(attrs map[string]any, service string, actions ...string) []offer.IdentityPolicy {
	if Of(attrs) == "" {
		return nil
	}
	return []offer.IdentityPolicy{{
		Effect: "Allow", Actions: actions, Resources: []offer.Value{offer.RefTo(OutputARN, "")},
		Condition: []perm.Operator{{Name: "StringLike", Keys: []perm.Key{{Name: "kms:ViaService", Values: []string{service + ".*.amazonaws.com"}}}}},
	}}
}

// Pair gives the key's ARN to a function, or nothing. The credentials of a function's limits need it (DD-37), as they are
// made when the function runs.
func Pair(attrs map[string]any) []offer.Effect {
	if Of(attrs) == "" {
		return nil
	}
	const (
		shortest = len("arn:aws:kms:us-east-1:123456789012:key/12345678-1234-1234-1234-123456789012")
		longest  = len("arn:aws-us-gov:kms::123456789012:key/12345678-1234-1234-1234-123456789012") + naming.MaxRegionLength
	)
	return []offer.Effect{offer.Pair(OutputARN, offer.RefTo(OutputARN, ""), offer.Between(shortest, longest))}
}

// KeyIn is the ARN of the key in a statement of Use, for a consumer whose module writes its role's policy itself.
func KeyIn(p offer.RenderedPolicy) (arn string, ok bool) {
	if len(p.Resources) != 1 || slices.ContainsFunc(p.Actions, func(a string) bool { return !strings.HasPrefix(a, "kms:") }) {
		return "", false
	}
	return p.Resources[0], true
}
