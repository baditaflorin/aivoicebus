package msg

import "testing"

func TestRecordsAreNotWork(t *testing.T) {
	for key, record := range map[string]bool{OwnerKey("service:gateway"): true, SSHKeyPrefix + "host:buildbox": true,
		SSHKeyPrefix + "user:lap": true, "deploy:prod": false, "buildbox": false, LineKey("deploy:prod"): false} {
		if got := IsRecordKey(key); got != record {
			t.Errorf("IsRecordKey(%q) = %v", key, got)
		}
	}
	if SameLeaseThing("buildbox", SSHKeyPrefix+"host:buildbox") {
		t.Error("a key record is not another spelling of the thing somebody holds")
	}
}
