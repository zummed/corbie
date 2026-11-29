// Package time is the plugin that turns an instant into the date and time
// of day a time zone's clock shows, and back, with the zone names and the
// rule timers use.
package time

import (
	"math"
	"time"

	"github.com/zummed/corbie/machine"
	"github.com/zummed/corbie/plugin"
)

func init() {
	plugin.Register(&plugin.Module{Name: "time", Page: page, Calls: map[string]*plugin.Call{
		"clock":   {Options: []string{"zone"}, Do: clock},
		"instant": {Options: []string{"zone"}, Do: instant},
		"wait":    {Do: wait},
	}})
}

// The forms of a date and of a time of day, with seconds and without.
const (
	dateForm    = "2006-01-02"
	secondsForm = "15:04:05"
	minutesForm = "15:04"
)

// maxMS is the furthest instant from 1970 a script's Date holds.
const maxMS = 8.64e15

func clock(job *plugin.Job, first any, opt plugin.Options) (any, error) {
	ms, ok := first.(float64)
	if !ok || math.IsNaN(ms) || math.Abs(ms) > maxMS {
		return nil, plugin.Errorf(plugin.BadInput, "time.clock needs an instant first: milliseconds since 1970 UTC, as Date.now() gives")
	}
	zone, err := zoneOf(opt)
	if err != nil {
		return nil, err
	}
	at := time.UnixMilli(int64(math.Floor(ms))).In(zone)
	if at.Year() < 0 || at.Year() > 9999 {
		return nil, plugin.Errorf(plugin.BadInput, "time.clock gives dates in the years 0000 to 9999, and %.0f ms is in the year %d in %s", ms, at.Year(), zone)
	}
	return map[string]any{"date": at.Format(dateForm), "time": at.Format(secondsForm)}, nil
}

// wait returns once the time has passed, or when the job is stopped.
func wait(job *plugin.Job, first any, opt plugin.Options) (any, error) {
	ms, ok := first.(float64)
	// A longer wait is more than a Duration holds.
	length := ms * float64(time.Millisecond)
	if !ok || math.IsNaN(ms) || ms < 0 || length >= math.MaxInt64 {
		return nil, plugin.Errorf(plugin.BadInput, "time.wait needs how long to wait first, in milliseconds: a number, 0 or more and less than 9.2e12, which is 291 years")
	}
	select {
	case <-time.After(time.Duration(length)):
	case <-job.Context.Done():
	}
	return nil, nil
}

func instant(job *plugin.Job, first any, opt plugin.Options) (any, error) {
	bad := plugin.Errorf(plugin.BadInput, "time.instant needs a clock first: { date, time }, such as { date: \"2026-03-30\", time: \"07:30\" }")
	given, ok := first.(*plugin.Ordered)
	for name := range given.All() {
		if name != "date" && name != "time" {
			return nil, plugin.Errorf(plugin.BadInput, "time.instant takes a clock of { date, time }, and this one has %s too", name)
		}
	}
	if !ok || given.Len() != 2 {
		return nil, bad
	}
	date, okDate := given.Get("date").(string)
	hour, okTime := given.Get("time").(string)
	if !okDate || !okTime {
		return nil, bad
	}
	day, err := time.Parse(dateForm, date)
	if err != nil {
		return nil, plugin.Errorf(plugin.BadInput, "%q is not a date of the calendar, written YYYY-MM-DD", date)
	}
	form := secondsForm
	if len(hour) == len(minutesForm) {
		form = minutesForm
	}
	of, err := time.Parse(form, hour)
	if err != nil || len(hour) != len(form) {
		return nil, plugin.Errorf(plugin.BadInput, "%q is not a time of day, written HH:MM or HH:MM:SS", hour)
	}
	zone, err := zoneOf(opt)
	if err != nil {
		return nil, err
	}
	at := machine.At(day.Year(), day.Month(), day.Day(), of.Hour(), of.Minute(), of.Second(), zone)
	return float64(at.UnixMilli()), nil
}

// zoneOf reads the zone option, UTC by default.
func zoneOf(opt plugin.Options) (*time.Location, error) {
	name, err := opt.Text("zone", "UTC")
	if err != nil {
		return nil, err
	}
	zone, err := machine.Zone(name)
	if err != nil {
		return nil, plugin.Errorf(plugin.BadInput, "%v", err)
	}
	return zone, nil
}

const page = `time: this plugin turns an instant into a date and time of day in a time zone, and back, and waits.

  time.clock(ms, { zone })        gives { date, time }: what the zone's clock shows at the instant
  time.instant(clock, { zone })   gives the instant, in ms, at which the zone's clock shows that date and time
  time.wait(ms)                   returns after ms milliseconds

ms is an instant as Date.now() gives it: milliseconds since 1970 UTC. clock
is { date, time }, as time.clock gives it.

  date   YYYY-MM-DD
  time   HH:MM:SS from time.clock; HH:MM or HH:MM:SS to time.instant

Options:
  zone   a name of the IANA time zone database, with its capitals, such as
         Europe/London; default UTC

- A time the zone's clock skips on a day is the moment the clock jumps past
  it, and a time the clock shows twice is the first, as timers have it.
  time.clock does not say which of the two times it shows.
- A day in a zone is not always 24 hours long, so a script steps a day on
  date, as the second example does, and never adds 86400000 to ms.
- A script reads a clock's fields as clock.date and clock.time, since a
  variable named time would hide the plugin.
- time.wait is for a short wait inside one job, such as the seconds a 429
  answer's Retry-After header asks for. The job's timeout: counts the wait,
  and the job keeps its place on its runner. A longer wait is a statechart's
  timer or a job's restart: delay.
- A time a definition writes is a timer's. A time worked out from data is
  time.instant's, and a statechart waits for it with a timer of
  "${Math.max(0, at - Date.now())}ms".

Errors:
  bad_input   a date or a time of day the calendar does not have, an instant
              outside the years 0000 to 9999 in the zone, a clock with another
              field, an unknown zone, Local, the zone of whichever computer
              reads it, or a wait that is not a number of 0 or more

Needs nothing.

07:30 in London is 07:30 UTC before the clocks change in March 2026, and 06:30
UTC after. The clock skips 01:30 on 29 March and shows it twice on 25 October.

    const zone = "Europe/London"
    time.instant({ date: "2026-03-27", time: "07:30" }, { zone })   // gives Date.UTC(2026, 2, 27, 7, 30)
    time.instant({ date: "2026-03-30", time: "07:30" }, { zone })   // gives Date.UTC(2026, 2, 30, 6, 30)
    time.instant({ date: "2026-03-29", time: "01:30" }, { zone })   // gives Date.UTC(2026, 2, 29, 1, 0)
    time.instant({ date: "2026-10-25", time: "01:30" }, { zone })   // gives Date.UTC(2026, 9, 25, 0, 30)

This script works out the next 07:30 in London after 09:00 on 28 March 2026:
today's if it is still to come, and otherwise tomorrow's.

    const zone = "Europe/London"
    const now = Date.UTC(2026, 2, 28, 9, 0)
    const clock = time.clock(now, { zone })   // gives { date: "2026-03-28", time: "09:00:00" }
    const [y, m, d] = clock.date.split("-").map(Number)
    const at = (day) => time.instant({ date: time.clock(Date.UTC(y, m - 1, day)).date, time: "07:30" }, { zone })
    at(d) > now ? at(d) : at(d + 1)           // gives Date.UTC(2026, 2, 29, 6, 30)

This script waits a tenth of a second.

    const before = Date.now()
    time.wait(100)
    Date.now() - before >= 100                // gives true
`
