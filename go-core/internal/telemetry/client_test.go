package telemetry

import (
	"encoding/json"
	"testing"
)

func TestBuckets(t *testing.T) {
	if DBBucket(1000) != "1k-10k" || SyncOKBucket(90) != "90-100" || FirstSyncBucket(0, false) != "never" || UptimeDaysBucket(30) != "8-30" {
		t.Fatal("bucket")
	}
}
func TestUUID(t *testing.T) {
	id := uuid4()
	if !validUUID(id) {
		t.Fatal(id)
	}
}
func TestMerge(t *testing.T) {
	m := MergeDomainRules(map[string]json.RawMessage{"a": json.RawMessage("1"), "b": json.RawMessage("2")}, map[string]json.RawMessage{"a": json.RawMessage("3")})
	if string(m["a"]) != "3" || string(m["b"]) != "2" {
		t.Fatal(m)
	}
}
func TestBackoffSequence(t *testing.T) {
	if Backoff(0) != 1*60*1e9 || Backoff(1) != 5*60*1e9 || Backoff(2) != 15*60*1e9 || Backoff(3) != 15*60*1e9 {
		t.Fatal("backoff")
	}
}
func TestCompareVersion(t *testing.T) {
	if CompareVersion("1.2.0", "1.10.0") >= 0 || CompareVersion("1.10.0", "1.2.0") <= 0 {
		t.Fatal("version")
	}
}
