package apigen

import (
	"fmt"

	"github.com/jarrod-lowe/rdk/internal/openapi"
)

// A schema and its fields can each say of which data classification they are (DD-89). Code reads that from struct tags. As Go
// has none for a whole struct, a field called _ has that one: it holds nothing, and is not in the JSON.

// classifiedKey is the name of the tag.
const classifiedKey = "data_classification"

// classifiedTag is the tag for a classification, whose name has small letters, digits and dashes only.
func classifiedTag(class string) string { return fmt.Sprintf("%s:%q", classifiedKey, class) }

// statedBy is the classification that a schema itself says it has, or "".
func statedBy(s *openapi.Schema) string {
	if len(s.Stated) == 0 {
		return ""
	}
	return s.Stated[0].Class
}

// classifiedTagOf is the tag of a field of s, or "": what s says, then what it uses says, then what is around it.
func (g *generator) classifiedTagOf(s *openapi.Schema) string {
	for range len(g.doc.Schemas) + 100 { // a list can have itself inside it, and no schema is as deep as that
		switch class := statedBy(s); {
		case class != "":
			return classifiedTag(class)
		case s.Ref != "":
			s = g.doc.Schemas[s.Ref]
			continue
		case s.Items != nil:
			s = s.Items
			continue
		}
		break
	}
	if g.within == "" {
		return ""
	}
	return classifiedTag(g.within)
}

// alsoTagged is a field, as Go has it, with the tag of its schema if there is one.
func (g *generator) alsoTagged(field string, s *openapi.Schema) string {
	if tag := g.classifiedTagOf(s); tag != "" {
		return field + " `" + tag + "`"
	}
	return field
}

// classifiedNote is the classification in the comment of a type that is no struct of its own, and so has no place for a tag.
func classifiedNote(base, s *openapi.Schema) string {
	if statedBy(s) == "" || s.Ref == "" && base.Type == openapi.TypeObject {
		return ""
	}
	return fmt.Sprintf("//\n// Its data classification is %s.\n", statedBy(s))
}
