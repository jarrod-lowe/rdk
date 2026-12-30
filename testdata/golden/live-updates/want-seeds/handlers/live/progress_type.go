// Package live has the messages of the live updates live. The code that sends them is in
// rdk-managed/live-updates/live, and has these types too.
package live

// Progress is a message, which is sent as JSON to everyone who listens to a channel. Send only what
// does little harm if someone sees it late, such as IDs, and never content.
//
// rdk created this file once, with no fields; it is yours to fill in, and rdk will not touch it
// again.
type Progress struct{}
