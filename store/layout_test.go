package store

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func Test_store_numbered_names_sort_by_number(t *testing.T) {
	var names []string
	for _, n := range []int{10, 9, 1, 100, 2, 99999} {
		names = append(names, Step("ctl", "c1/i", n), Emit("ctl", "c1/i", 3, n))
	}
	slices.Sort(names)
	last := map[bool]int{}
	for _, name := range names {
		emit := strings.Contains(name, "/emits/")
		if n := Number(name); n <= last[emit] {
			t.Fatalf("%s sorts after number %d", name, last[emit])
		} else {
			last[emit] = n
		}
	}
}

func Test_store_wake_names_sort_by_time(t *testing.T) {
	base := time.Date(2026, 10, 10, 9, 59, 59, 5e6, time.FixedZone("far", 11*3600))
	times := []time.Time{base, base.Add(time.Millisecond), base.Add(995 * time.Millisecond).In(time.UTC),
		base.Add(time.Hour).In(time.FixedZone("west", -8*3600)), base.Add(300 * 24 * time.Hour)}
	var names []string
	for i := len(times) - 1; i >= 0; i-- {
		names = append(names, Wake("ctl", times[i], "c1/i", "timer.x"))
	}
	slices.Sort(names)
	for i, name := range names {
		at, run, what, ok := ParseWake("ctl", name)
		if !ok || !at.Equal(times[i].Truncate(time.Millisecond)) || run != "c1/i" || what != "timer.x" {
			t.Fatalf("wake %d is %s: %v %s %s", i, name, at, run, what)
		}
	}
}

func Test_store_message_names_sort_in_order_sent(t *testing.T) {
	var s Sender
	now := time.Date(2026, 10, 10, 12, 0, 0, 0, time.UTC)
	var names []string
	for i := range 1000 {
		at := now
		if i%3 == 0 {
			at = now.Add(-time.Duration(i) * time.Second) // the clock steps back
		}
		names = append(names, s.Next(at))
	}
	if !slices.IsSorted(names) || len(slices.Compact(slices.Clone(names))) != len(names) {
		t.Fatal("names do not sort in the order sent")
	}
}

func Test_store_no_name_is_a_path_above_another(t *testing.T) {
	now := time.Date(2026, 10, 10, 12, 0, 0, 0, time.UTC)
	i := NewRun("c1", now)
	child := ChildRun(i, now, "fetch.0")
	names := []string{
		VersionName, Message("ctl", "c1", "m1"), Receipt("ctl", "c1", "m1"),
		RunningHead("ctl", i), FinishedHead("ctl", i), RunningHead("ctl", child),
		Step("ctl", i, 1), Emit("ctl", i, 1, 1), Blob("ctl", i, "b1"), Step("ctl", child, 1),
		Wake("ctl", now, i, "timer.x"), Trust("ctl", "r1"),
		Message("r1", "ctl", JobMessage(i, "fetch")), Taken("r1", now, JobMessage(i, "fetch")),
		Message("ctl", "ctl", LinkMessage(i, 3, 0, "start")),
		ReceiptBlob("ctl", "c1", "m1", "b1"), Result("ctl", "c1", "m1"), Upload("ctl", "c1", "m2", "f1"),
		Tree("ctl", "/home"), LocationFile("ctl", "/home/boiler"), LocationBlob("ctl", "/home/boiler", "b1"),
		Key("ctl", "/home/boiler", ""), Key("ctl", "/home/rooms", "k"),
		LocationFile("ctl", "/project/.work/review"), LocationFile("ctl", "/project/.work"),
		Secret("ctl", "/", "KEY"), Secret("ctl", "/home", "KEY"), Secret("ctl", "/home", "+"),
		Value("ctl", "/", "HUB"), Value("ctl", "/home/boiler", "HUB"),
		// A location may be named as an entry's kind is, under a prefix
		// that holds entries.
		LocationFile("ctl", "/home/secrets"), LocationFile("ctl", "/home/tree"), LocationFile("ctl", "/file"),
	}
	for _, a := range names {
		if err := checkName(a); err != nil {
			t.Error(err)
		}
		for _, b := range names {
			if strings.HasPrefix(b, a+"/") {
				t.Errorf("%s is a path above %s", a, b)
			}
		}
	}
	if CheckRun(i) != nil || CheckRun(child) != nil || CheckRun("c1/../x") == nil || CheckRun("x") == nil {
		t.Fatal("run names are not checked")
	}
	if RunClient(child) != "c1" || RunOf("ctl", Step("ctl", child, 4)) != child || RunOf("ctl", RunningHead("ctl", i)) != i {
		t.Fatal("a run's name does not say where it is")
	}
	if at, err := RunTime(child); err != nil || !at.Equal(now) {
		t.Fatalf("a run's name does not carry its time: %v %v", at, err)
	}
	if ChildRun(i, now, "fetch.0") != child || ChildRun(i, now, "fetch.1") == child {
		t.Fatal("a child's name does not follow from what asked for it")
	}
}

// A location's entries are under "+", and no part of a location is "+": so
// no location's entries are a path above another's. A part that starts
// with a dot is kept after a "#", which no part of a location holds.
func Test_store_location_part_cannot_be_plus(t *testing.T) {
	for _, location := range []string{"/", "/home", "/home/devices/boiler", "/a-b_c/d:e", "/project/.work/review", "/.x", "/...", "/a b/%20"} {
		if err := CheckLocation(location); err != nil {
			t.Errorf("%s: %v", location, err)
		}
	}
	for _, location := range []string{"", "home", "home/x", "/home/", "//home", "/home//x", "/+", "/home/+",
		"/home/+/secrets", "/home/.", "/home/..", "/home/../x", "/.", "/a#b", "/#.work", "/home/a\\b", "/a\nb", "/.a\nb", "/sta*", "/home/*", "/home/**", "/a*b/c"} {
		if err := CheckLocation(location); err == nil {
			t.Errorf("%q was taken as a location", location)
		}
	}
	for _, location := range []string{"/", "/home", "/home/devices/boiler", "/project/.work/review"} {
		for _, name := range []string{LocationFile("ctl", location), Secret("ctl", location, "K"), Key("ctl", location, "k")} {
			if at, _, ok := ParseLocation("ctl", name); !ok || at != location {
				t.Errorf("%s is read as at %q", name, at)
			}
		}
	}
	if at, entry, ok := ParseLocation("ctl", Secret("ctl", "/home", "+")); !ok || at != "/home" || entry != "secrets/+" {
		t.Errorf("a secret named + is read as %q %q", at, entry)
	}
	if got := Above("/home/devices/boiler"); !slices.Equal(got, []string{"/home/devices/boiler", "/home/devices", "/home", "/"}) {
		t.Errorf("above /home/devices/boiler is %v", got)
	}
	if got := Above("/"); !slices.Equal(got, []string{"/"}) {
		t.Errorf("above / is %v", got)
	}
	if Secret("ctl", "/", "K") != "ctl/locations/+/secrets/K" || Secret("ctl", "/home", "K") != "ctl/locations/home/+/secrets/K" ||
		LocationFile("ctl", "/project/.work/review") != "ctl/locations/project/#.work/review/+/file" {
		t.Error("secrets are not where the layout draws them")
	}
	if message, ok := ReceiptMessage("ctl", ReceiptBlob("ctl", "c1", "m1", "b")); !ok || message != "m1" {
		t.Errorf("a receipt's blob is read as of %q", message)
	}
	if message, ok := ReceiptMessage("ctl", Result("ctl", "c1", "m1")); !ok || message != "m1" {
		t.Errorf("a call's result is read as of %q", message)
	}
}

// A location or a pattern as a definition writes it may be read from a
// tree's prefix, and a pattern holds *.
func TestCheckLocationParts(t *testing.T) {
	for _, written := range []string{"lamp", "home/lamp", "/home/lamp", "/home/*", "/home/**", "a*b/c", ".work/x"} {
		if err := CheckLocationParts(written); err != nil {
			t.Errorf("%q: %v", written, err)
		}
	}
	for _, written := range []string{"", "/", "a/", "/a/", "a//b", "../x", "a/./b", "/home/..", "+", "a/+/b", "/a#b", "a\\b", "a\nb"} {
		if err := CheckLocationParts(written); err == nil {
			t.Errorf("%q passed", written)
		}
	}
}

// Each reader gives back what its maker made, and ok false for a name of
// another form, or with a part too many or too few.
func TestReadersGiveBackWhatMakersMade(t *testing.T) {
	if sender, message, ok := MessageOf("ctl", Message("ctl", "c1", "m1")); !ok || sender != "c1" || message != "m1" {
		t.Errorf("a message is read as from %q, %q", sender, message)
	}
	for _, name := range []string{"ctl/inbox/c1", "ctl/inbox/c1/m1/x", "r1/inbox/c1/m1", "ctl/receipts/c1/m1", "ctl/inbox",
		"ctl/inbox/c1/", "ctl/inbox//m1"} {
		if _, _, ok := MessageOf("ctl", name); ok {
			t.Errorf("%s is read as a message in ctl's inbox", name)
		}
	}

	at := time.Date(2026, 10, 10, 9, 59, 59, 123456789, time.FixedZone("far", 11*3600))
	var sender Sender
	for _, message := range []string{sender.Next(at), JobSubmit(at, "c1/i", 3, 0)} {
		if sent, ok := MessageTime(message); !ok || !sent.Equal(at.Truncate(time.Microsecond)) {
			t.Errorf("%s is read as sent at %v", message, sent)
		}
	}
	for _, message := range []string{"a-name-of-the-clients-own", "", "20261010T", Stamp(at) + "-abcdef", "owner-" + sender.Next(at)} {
		if _, ok := MessageTime(message); ok {
			t.Errorf("%q is read as carrying a time", message)
		}
	}

	if message, ok := UploadOf("ctl", Upload("ctl", "c1", "m1", "f1")); !ok || message != "m1" {
		t.Errorf("an upload is read as of %q", message)
	}
	for _, name := range []string{Uploaded("ctl", "c1", "m1"), "ctl/uploads/c1/m1/f1/x", "ctl/receipts/c1/m1/f1", "other/uploads/c1/m1/f1",
		Uploaded("ctl", "c1", "m1") + "/", "ctl/uploads/c1//f1"} {
		if _, ok := UploadOf("ctl", name); ok {
			t.Errorf("%s is read as an upload", name)
		}
	}

	if !IsReceiptBlob("ctl", ReceiptBlob("ctl", "c1", "m1", "b1")) {
		t.Error("a receipt's blob is not read as one")
	}
	for _, name := range []string{Receipt("ctl", "c1", "m1"), Result("ctl", "c1", "m1"), ReceiptBlobs("ctl", "c1", "m1"),
		"ctl/receipts/c1/m1/blobs/b1/x", "ctl/receipts/c1/m1/files/b1", "ctl/uploads/c1/m1/blobs/b1", "other/receipts/c1/m1/blobs/b1",
		ReceiptBlobs("ctl", "c1", "m1") + "/", "ctl/receipts//m1/blobs/b1"} {
		if IsReceiptBlob("ctl", name) {
			t.Errorf("%s is read as a receipt's blob", name)
		}
	}
	for _, name := range []string{Receipt("ctl", "c1", "m1"), Result("ctl", "c1", "m1"), ReceiptBlob("ctl", "c1", "m1", "b1")} {
		if message, ok := ReceiptMessage("ctl", name); !ok || message != "m1" {
			t.Errorf("%s is read as of %q", name, message)
		}
	}
	for _, name := range []string{Receipts("ctl", "c1"), "ctl/receipts/c1/m1", "ctl/receipts/c1/m1/blobs/b1/x", "ctl/receipts/c1//receipt"} {
		if _, ok := ReceiptMessage("ctl", name); ok {
			t.Errorf("%s is read as a receipt's", name)
		}
	}
	if stamped, err := ParseStamp(Stamp(at)); err != nil || !stamped.Equal(at.Truncate(time.Millisecond)) {
		t.Errorf("%s is read as %v: %v", Stamp(at), stamped, err)
	}
	for _, text := range []string{"", "20261010T095959", Stamp(at) + "-x", at.Format(stampMicro)} {
		if _, err := ParseStamp(text); err == nil {
			t.Errorf("%q is read as a stamp", text)
		}
	}
	if Uploads("ctl")+"/c1/m1" != Uploaded("ctl", "c1", "m1") {
		t.Errorf("%s is not where every client's uploads are", Uploads("ctl"))
	}
}
