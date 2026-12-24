package mcpserver

import (
	"regexp"
	"strconv"
	"time"
)

var relativeExpiry = regexp.MustCompile(`^([1-9][0-9]{0,3})([mhdw])$`)

// ParseExpires accepts an RFC 3339 timestamp or a relative duration such as
// 30m, 12h, 7d or 2w. Empty means "never".
func ParseExpires(value string, now time.Time) (*time.Time, error) {
	if value == "" {
		return nil, nil
	}
	var t time.Time
	if m := relativeExpiry.FindStringSubmatch(value); m != nil {
		n, _ := strconv.Atoi(m[1])
		unit := map[string]time.Duration{"m": time.Minute, "h": time.Hour, "d": 24 * time.Hour, "w": 7 * 24 * time.Hour}[m[2]]
		t = now.Add(time.Duration(n) * unit)
	} else {
		parsed, err := time.Parse(time.RFC3339, value)
		if err != nil {
			return nil, userError{"expires", "expires muss ein RFC-3339-Zeitpunkt (z. B. 2026-12-31T18:00:00+01:00) oder eine relative Dauer wie 30m, 12h, 7d oder 2w sein; leer = nie"}
		}
		t = parsed
	}
	if !t.After(now) {
		return nil, userError{"expires_past", "expires muss in der Zukunft liegen"}
	}
	t = t.UTC()
	return &t, nil
}
