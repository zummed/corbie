package run

import (
	"testing"

	"github.com/zummed/corbie/machine"
)

func TestAskRunSentToIsTheRunASendOrACallWentToOrStarted(t *testing.T) {
	for _, c := range []struct {
		ask  Ask
		want string
	}{
		{Ask{Kind: AskEvent, Location: "/home/room", Key: "1", Run: "c1/2"}, "c1/2"},
		{Ask{Kind: AskEvent, Location: "/home/room", Key: "1", To: "c1/3"}, "c1/3"},
		{Ask{Kind: AskEvent, Name: "watch", To: "c1/4"}, "c1/4"},
		{Ask{Kind: AskCall, Location: "/home/weather", Run: "c1/5"}, "c1/5"},
		{Ask{Kind: AskCall, Location: "/home/clock", To: "c1/6"}, "c1/6"},
		{Ask{Kind: AskAnswer, To: "c1/7", Answer: "ask"}, "c1/7"},
		{Ask{Kind: AskCall, Location: "/home/weather", Undelivered: true, Text: "it is not there"}, ""},
		{Ask{Kind: AskCancel, Name: "watch", Run: "c1/8"}, ""},
		{Ask{Kind: AskReceipt, Run: "c1/9"}, ""},
		{Ask{Kind: AskEnd, To: "c1/1"}, ""},
		{Ask{Kind: AskTell, To: "c1/1"}, ""},
	} {
		if got := c.ask.RunSentTo(); got != c.want {
			t.Errorf("%+v reached %q, not %q", c.ask, got, c.want)
		}
	}
}

func TestAskAddressIsWhereASendOrACallWasSent(t *testing.T) {
	key := "1"
	for _, c := range []struct {
		ask  Ask
		want machine.Address
	}{
		{Ask{Kind: AskEvent, Location: "/home/room", Key: "1", Run: "c1/2"}, machine.Address{At: "/home/room", Key: &key}},
		{Ask{Kind: AskEvent, Location: "/home/room", To: "c1/3", Direct: true}, machine.Address{At: "/home/room", Run: "c1/3"}},
		{Ask{Kind: AskEvent, Location: "/home/room", To: "c1/3"}, machine.Address{At: "/home/room"}},
		{Ask{Kind: AskEvent, Client: "c2"}, machine.Address{Client: "c2"}},
		{Ask{Kind: AskCall, Location: "/home/weather", Run: "c1/5"}, machine.Address{At: "/home/weather"}},
	} {
		got := c.ask.Address()
		if got.At != c.want.At || got.Client != c.want.Client || got.Run != c.want.Run || (got.Key == nil) != (c.want.Key == nil) ||
			got.Key != nil && *got.Key != *c.want.Key {
			t.Errorf("%+v was sent to %+v, not %+v", c.ask, got, c.want)
		}
	}
}

func TestAskStartsAJobForAScriptAChildACallACommandOrASendJob(t *testing.T) {
	job := &machine.Job{Name: "j"}
	for _, c := range []struct {
		ask  Ask
		want bool
	}{
		{Ask{Kind: AskScript, Name: "j", Job: job}, true},
		{Ask{Kind: AskChild, Name: "j", Job: job, Child: "c1/2"}, true},
		{Ask{Kind: AskCall, Name: "j", Job: job, Location: "/home/weather"}, true},
		{Ask{Kind: AskCommand, Name: "j", Job: job}, true},
		{Ask{Kind: AskEvent, Name: "j", Job: job, Location: "/home/room"}, true},
		{Ask{Kind: AskAnswer, Name: "j", Job: job, To: "c1/3", Answer: "ask"}, true},
		{Ask{Kind: AskEvent, Name: "watch", To: "c1/4"}, false},
		{Ask{Kind: AskAnswer, To: "c1/3", Answer: "ask"}, false},
		{Ask{Kind: AskHold, Name: "j", Job: job}, false},
		{Ask{Kind: AskFail, Name: "j"}, false},
		{Ask{Kind: AskCancel, Name: "j"}, false},
		{Ask{Kind: AskWake, What: "due.j~1"}, false},
	} {
		if got := c.ask.StartsJob(); got != c.want {
			t.Errorf("%+v starts a job: %v", c.ask, got)
		}
	}
}

func TestAskWhyAnEventWasNotDelivered(t *testing.T) {
	for _, c := range []struct {
		ask  Ask
		want string
	}{
		{Ask{Kind: AskEvent, Name: "watch", Undelivered: true}, "it is not running"},
		{Ask{Kind: AskEvent, Location: "/home/room", Undelivered: true, Text: "no run has the key 1"}, "no run has the key 1"},
		{Ask{Kind: AskCall, Location: "/home/room", Undelivered: true, Text: "the call was refused"}, "the call was refused"},
		{Ask{Kind: AskEvent, Location: "/home/room", To: "c1/2"}, ""},
		{Ask{Kind: AskNote, Text: "a note"}, ""},
	} {
		if got := c.ask.Why(); got != c.want {
			t.Errorf("%+v was not delivered because %q, not %q", c.ask, got, c.want)
		}
	}
}

func TestTimerOfAWake(t *testing.T) {
	for _, c := range []struct {
		wake, timer string
		ok          bool
	}{
		{WakeTimer + "pause~3", "pause", true},
		{"timer.bell.ring~12", "bell.ring", true},
		{"timer.pause", "pause", true},
		{"due.pause~3", "", false},
		{"timeout", "", false},
	} {
		if timer, ok := TimerOf(c.wake); timer != c.timer || ok != c.ok {
			t.Errorf("the wake %s is for the timer %q, %v", c.wake, timer, ok)
		}
	}
}

// A note of a send is read back from the names the controller gives it:
// why it was not delivered, or the run its event went to.
func TestSendNoteReadsWhatTheControllerNamed(t *testing.T) {
	undelivered := Arrived{Event: machine.Event{Name: KindNote, Data: "the event go sent to /a" + NotDelivered + "it is not running"},
		Source: "ctl/inbox/ctl/" + UndeliveredNote("m1"), Own: true}
	moved := Arrived{Event: machine.Event{Name: KindNote, Data: "went elsewhere"},
		Source: "ctl/inbox/ctl/" + MovedNote("m2", "/a/r2"), Own: true}
	other := Arrived{Event: machine.Event{Name: KindNote, Data: "a note"}, Source: "ctl/inbox/ctl/m3", Own: true}
	if n, ok := undelivered.SendNote(); !ok || n.Message != "m1" || n.Why != "it is not running" || n.MovedTo("/a/r1") != "" {
		t.Errorf("an undelivered note reads %+v, %v", n, ok)
	}
	if n, ok := moved.SendNote(); !ok || n.Message != "m2" || n.Why != "" || n.MovedTo("/a/r1") != "/a/r2" {
		t.Errorf("a moved note reads %+v, %v", n, ok)
	}
	if _, ok := other.SendNote(); ok {
		t.Error("a note of no send reads as one")
	}
	movedThen := Arrived{Event: machine.Event{Name: KindNote, Data: "went elsewhere"},
		Source: "ctl/inbox/ctl/" + MovedNote("m1", "/a/r2"), Own: true}
	first, _ := movedThen.SendNote()
	then, _ := undelivered.SendNote()
	if n := first.With(then); n.Message != "m1" || n.Why != "it is not running" || n.MovedTo("/a/r1") != "/a/r2" {
		t.Errorf("two notes of one send read together as %+v", n)
	}
}
