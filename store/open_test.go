package store

import "testing"

func TestKindOf(t *testing.T) {
	for address, want := range map[string]AddressKind{
		"/var/corbie":                   DirectoryAddress,
		"store":                         DirectoryAddress,
		"file:///var/corbie":            DirectoryAddress,
		"~/corbie":                      DirectoryAddress,
		"corbie://desk:8372":            ServedAddress,
		"s3://corbie/store?region=eu-1": BucketAddress,
		"memory:":                       MemoryAddress,
	} {
		if got := KindOf(address); got != want {
			t.Errorf("%s is of kind %v, not %v", address, got, want)
		}
	}
}

// Open opens each kind of store from its address alone, and a served
// directory with what the party proves.
func TestOpen(t *testing.T) {
	fake := newFakeS3(t)
	key := fake.newKey(Party{Kind: Owner})
	t.Setenv("AWS_ACCESS_KEY_ID", key.id)
	t.Setenv("AWS_SECRET_ACCESS_KEY", key.secret)
	t.Setenv("AWS_SESSION_TOKEN", "")
	served := newServedDirectory(t)
	owner := served.as(Party{Kind: Owner, Name: "owner"})
	proof := Proof{Party: "owner", Cert: certificateOf(t, served.parties["owner"].key), Controller: keyOf(served.controller)}
	for _, address := range []string{t.TempDir(), "file://" + t.TempDir(), "memory:", fake.address(), served.address} {
		s, err := Open(address, proof)
		if err != nil {
			t.Fatalf("%s: %v", address, err)
		}
		if err := SetUp(ctx, s); err != nil {
			t.Fatalf("%s: %v", address, err)
		}
	}
	if err := Check(ctx, owner); err != nil {
		t.Fatalf("the served directory set up through Open: %v", err)
	}
	none := "store: a served directory is opened by a controller, a runner or a client, with its identity, and there is none here"
	for what, p := range map[string]Proof{"no proof": {}, "no controller's key": {Party: "owner", Cert: proof.Cert}} {
		if _, err := Open(served.address, p); err == nil || err.Error() != none {
			t.Errorf("a served directory opened with %s gave %v", what, err)
		}
	}
	if _, err := Open("", Proof{}); err == nil {
		t.Fatal("an empty address was opened")
	}
}
