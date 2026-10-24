package client

import (
	"encoding/json"
	"strings"
	"testing"
)

// The write path (toWrite) needs the issue id and the _Contract_ attribute id,
// which Worklog keeps in unexported fields.
func TestWorklogKeepsWriteShapeFields(t *testing.T) {
	var w Worklog
	data := `{"tempoWorklogId":5,"originTaskId":9000001,"issue":{"key":"ACM-1","id":9000001},
		"attributes":{"_Contract_":{"workAttributeId":1,"value":"1000000004"},"Other":{"workAttributeId":2,"value":"x"}}}`
	if err := json.Unmarshal([]byte(data), &w); err != nil {
		t.Fatal(err)
	}
	if w.originTaskID != 9000001 || w.contractAttrID != 1 || w.Account != "1000000004" {
		t.Errorf("%+v", w)
	}
	out, _ := json.Marshal(w)
	if strings.Contains(string(out), "9000001") {
		t.Errorf("unexported fields leaked: %s", out)
	}
}
