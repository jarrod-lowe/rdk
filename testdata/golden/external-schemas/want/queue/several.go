package queue

import (
	"context"
	"encoding/json"
	"strings"
)

// Several is the Route of a queue whose messages are of several schemas. Each has the same field, with another value in
// it, and routes has the way for each value as text. A message with no such value fails, like any other that is wrong.
func Several(field string, routes map[string]Route) Route {
	const what = "it is of none of the queue's schemas"
	return Route{func(ctx context.Context, raw Message[string]) error {
		if body := strings.TrimSpace(raw.Body); json.Valid([]byte(body)) && !strings.HasPrefix(body, "{") {
			return &ownError{what, "it is no object"}
		}
		fields, err := decode[map[string]json.RawMessage](raw.Body)
		if err != nil {
			return err
		}
		given, there := fields[field]
		if !there {
			return &ownError{what, "it has no field " + field + ", which says of which it is"}
		}
		value := strings.TrimSpace(string(given))
		if strings.HasPrefix(value, `"`) {
			if err := json.Unmarshal(given, &value); err != nil {
				return &ownError{what, "its field " + field + " cannot be read"}
			}
		}
		route, known := routes[value]
		if !known {
			return &ownError{what, "its field " + field + " has a value that none of them has"}
		}
		return route.handle(ctx, raw)
	}}
}
