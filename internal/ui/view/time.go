package view

import (
	"strconv"
	"time"

	g "maragu.dev/gomponents"
	h "maragu.dev/gomponents/html"
)

var Oslo = mustLoadLocation("Europe/Oslo")

func mustLoadLocation(name string) *time.Location {
	loc, err := time.LoadLocation(name)
	if err != nil {
		panic(err)
	}
	return loc
}

func FormatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.In(Oslo).Format("2006-01-02 15:04:05")
}

func RelativeTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := time.Since(t)
	if d < 0 {
		return FormatTime(t)
	}
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return formatUnit(int(d/time.Minute), "m")
	case d < 24*time.Hour:
		return formatUnit(int(d/time.Hour), "h")
	case d < 48*time.Hour:
		return "yesterday"
	case d < 30*24*time.Hour:
		return formatUnit(int(d/(24*time.Hour)), "d")
	case d < 365*24*time.Hour:
		return formatUnit(int(d/(30*24*time.Hour)), "mo")
	default:
		return formatUnit(int(d/(365*24*time.Hour)), "y")
	}
}

func formatUnit(n int, unit string) string {
	return strconv.Itoa(n) + unit + " ago"
}

// RelativeFuture formats a future time compactly ("in 3h"). Past times yield
// "now", zero times "".
func RelativeFuture(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := time.Until(t)
	switch {
	case d <= 0:
		return "now"
	case d < time.Minute:
		return "in <1m"
	case d < time.Hour:
		return "in " + strconv.Itoa(int(d/time.Minute)) + "m"
	case d < 48*time.Hour:
		return "in " + strconv.Itoa(int(d/time.Hour)) + "h"
	default:
		return "in " + strconv.Itoa(int(d/(24*time.Hour))) + "d"
	}
}

// TimeSpan renders a <time> element showing the relative time ("3h ago") with
// the exact timestamp as a hover tooltip. Zero times render nothing. Extra
// attrs (e.g. h.Class) are added to the element.
func TimeSpan(t time.Time, attrs ...g.Node) g.Node {
	return timeElement(t, RelativeTime(t), attrs)
}

// FutureTimeSpan is TimeSpan for future times ("in 3h").
func FutureTimeSpan(t time.Time, attrs ...g.Node) g.Node {
	return timeElement(t, RelativeFuture(t), attrs)
}

func timeElement(t time.Time, text string, attrs []g.Node) g.Node {
	if t.IsZero() {
		return nil
	}
	return g.El("time",
		g.Group(attrs),
		g.Attr("datetime", t.UTC().Format(time.RFC3339)),
		g.Attr("data-tooltip", FormatTime(t)),
		g.Text(text),
	)
}

// TimeCell renders a table cell (<td>) displaying a relative time string with
// the full timestamp as a tooltip. A data-sort-value attribute carries the
// UTC RFC3339 timestamp so sortable tables sort chronologically rather than
// alphabetically. Zero times are shown as a muted "never" label. Extra attrs
// (e.g. h.Class) are prepended to the element.
func TimeCell(t time.Time, attrs ...g.Node) g.Node {
	all := make([]g.Node, 0, len(attrs)+2)
	all = append(all, attrs...)
	all = append(all, g.Attr("data-sort-value", t.UTC().Format(time.RFC3339)))
	if t.IsZero() {
		all = append(all, h.Span(h.Class("text-muted"), g.Text("never")))
	} else {
		all = append(all, TimeSpan(t))
	}
	return h.Td(all...)
}
