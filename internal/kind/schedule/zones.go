package schedule

import (
	"archive/zip"
	"bytes"
	_ "embed"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/schema"
	"github.com/jarrod-lowe/rdk/internal/suggest"
)

// zoneData is the time zones of the IANA database, release 2026c: lib/time/zoneinfo.zip of Go 1.27.5.
// The IANA has put the database in the public domain. To update it, copy that file from a newer Go, and
// change the release here, which update.bash beside the file says.
//
// It is a copy, and not Go's package time/tzdata, as time.LoadLocation takes the machine's time zones
// before that one. The same definition would then be right on one laptop and wrong on another (DD-1).
//
//go:embed zoneinfo/zoneinfo.zip
var zoneData []byte

const (
	utc       = "UTC"
	zoneField = "time_zone"
	oneZone   = "Pacific/Auckland" // for messages
)

// zoneAreas are the first parts of the names that say a place. The others are old names (NZ, US/Pacific),
// abbreviations (EST) and offsets (Etc/GMT+12).
var zoneAreas = []string{"Africa", "America", "Antarctica", "Arctic", "Asia", "Atlantic", "Australia", "Europe", "Indian", "Pacific"}

var zoneFiles = sync.OnceValues(func() (map[string]*zip.File, error) {
	r, err := zip.NewReader(bytes.NewReader(zoneData), int64(len(zoneData)))
	if err != nil {
		return nil, err
	}
	out := map[string]*zip.File{}
	for _, f := range r.File {
		area, place, _ := strings.Cut(f.Name, "/")
		if f.Name == utc || place != "" && !strings.HasSuffix(place, "/") && slices.Contains(zoneAreas, area) {
			out[f.Name] = f
		}
	}
	return out, nil
})

// zoneNames is every name that a schedule can have, sorted.
var zoneNames = sync.OnceValue(func() []string {
	files, _ := zoneFiles()
	out := make([]string, 0, len(files))
	for name := range files {
		out = append(out, name)
	}
	slices.Sort(out)
	return out
})

// location reads a time zone from rdk's own copy, and from nowhere else.
func location(zone string) (*time.Location, error) {
	files, err := zoneFiles()
	if err != nil {
		return nil, err
	}
	f, ok := files[zone]
	if !ok {
		return nil, fmt.Errorf("there is no time zone %q", zone)
	}
	r, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer func() { _ = r.Close() }()
	b, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	return time.LoadLocationFromTZData(zone, b)
}

// checkZone refuses what does not name a place, as only that says when the clocks change.
func checkZone(zone string) *schema.FieldError {
	if _, err := location(zone); err == nil {
		return nil
	}
	hint := "write one from the IANA time zone database, such as " + oneZone + ", or UTC. An offset or an abbreviation does not say when summer time is"
	if near, ok := nearestZone(zone); ok {
		hint = fmt.Sprintf("did you mean %q?", near)
	}
	return &schema.FieldError{Code: diag.CodeScheduleTimeZone, Field: zoneField,
		Summary: fmt.Sprintf("%q is %q, which is not the time zone of a place", zoneField, zone), Hint: hint}
}

func nearestZone(zone string) (string, bool) {
	for _, same := range []string{"UTC", "GMT", "UCT", "Z", "Zulu", "Universal", "Etc/UTC", "Etc/GMT", "Etc/UCT"} {
		if strings.EqualFold(zone, same) {
			return utc, true
		}
	}
	// A city alone, or with a space.
	city := strings.ReplaceAll(strings.TrimSpace(zone), " ", "_")
	for _, name := range zoneNames() {
		if strings.EqualFold(name, city) || strings.EqualFold(name[strings.LastIndex(name, "/")+1:], city) {
			return name, true
		}
	}
	if len(zone) < 5 { // an abbreviation, which is near to nothing
		return "", false
	}
	return suggest.Nearest(zone, zoneNames())
}
