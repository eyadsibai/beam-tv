//go:build linux || darwin

package lg

import (
	"encoding/json"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/sim/simtest"
)

func TestAlertOwnIDAndSafePayload(t *testing.T) {
	simtest.Turn(t)
	s := tvOn(t)
	c := dial(t, s)
	const create = "system.notifications/createAlert"
	const closeAlert = "system.notifications/closeAlert"
	ask := func(uri, payload string, success bool) map[string]any {
		t.Helper()
		if err := c.Send(request(uri, payload)); err != nil {
			t.Fatal(err)
		}
		var reply struct {
			Payload map[string]any
		}
		if err := json.Unmarshal([]byte(hear(t, c, "returnValue")), &reply); err != nil {
			t.Fatal(err)
		}
		if reply.Payload["returnValue"] != success {
			t.Fatalf("%s returned %v; want success=%t", uri, reply.Payload, success)
		}
		return reply.Payload
	}
	first := ask(create, `{"message":"Dinner","buttons":[{"label":"OK"}]}`, true)["alertId"]
	second := ask(create, `{"title":"Kitchen","message":"العشاء جاهز","buttons":[{"label":"موافق"}]}`, true)["alertId"]
	if a, ok := first.(string); !ok || a == "" || second == first || second == nil {
		t.Fatalf("each alert needs a unique nonempty ID: %v, %v", first, second)
	}
	for _, bad := range []string{
		`{"message":"Dinner","buttons":[{"label":"OK","onClick":"luna://arbitrary"}]}`,
		`{"message":"Dinner","buttons":[{"label":"OK"},{"label":"Other"}]}`,
		`{"message":"Dinner","buttons":[]}`,
		`{"message":"Dinner","buttons":[{"label":"Run"}]}`,
		`{"message":"Dinner","buttons":[{"label":"OK"}],"onclose":{"uri":"other"}}`,
		`{"message":"Dinner","buttons":[{"label":"OK"}],"onfail":{"uri":"other"}}`,
		`{"message":"Dinner","buttons":[{"label":"OK"}],"title":42}`,
	} {
		ask(create, bad, false)
	}
	encoded, _ := json.Marshal(s.State())
	var state struct {
		Alerts []struct {
			ID, Title, Message, Button string
		}
	}
	if err := json.Unmarshal(encoded, &state); err != nil {
		t.Fatal(err)
	}
	if len(state.Alerts) != 2 || state.Alerts[1].ID != second || state.Alerts[1].Message != "العشاء جاهز" || state.Alerts[1].Title != "Kitchen" || state.Alerts[1].Button != "موافق" {
		t.Fatalf("open alerts: %+v", state.Alerts)
	}
	ask(closeAlert, `{"alertId":"missing"}`, false)
	ask(closeAlert, `{"alertId":"`+first.(string)+`","action":"other"}`, false)
	ask(closeAlert, `{"alertId":"`+first.(string)+`"}`, true)
	encoded, _ = json.Marshal(s.State())
	if err := json.Unmarshal(encoded, &state); err != nil {
		t.Fatal(err)
	}
	if len(state.Alerts) != 1 || state.Alerts[0].ID != second {
		t.Fatalf("closing one changed another: %+v", state.Alerts)
	}
	ask(closeAlert, `{"alertId":"`+first.(string)+`"}`, false)
	if err := s.Set(map[string]any{"errors": map[string]string{"ssap://" + create: "401 refused"}}); err != nil {
		t.Fatal(err)
	}
	if err := c.Send(request(create, `{"message":"Dinner","buttons":[{"label":"OK"}]}`)); err != nil {
		t.Fatal(err)
	}
	hear(t, c, "401 refused")
	encoded, _ = json.Marshal(s.State())
	if err := json.Unmarshal(encoded, &state); err != nil {
		t.Fatal(err)
	}
	if len(state.Alerts) != 1 || state.Alerts[0].ID != second {
		t.Fatal("refused creation changed open alerts")
	}
}

func TestViewerDismissalIsDistinguishedFromUnknownAlert(t *testing.T) {
	simtest.Turn(t)
	s := tvOn(t)
	c := dial(t, s)
	ask := func(uri string, payload map[string]any) map[string]any {
		t.Helper()
		data, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Send(request(uri, string(data))); err != nil {
			t.Fatal(err)
		}
		var reply struct{ Payload map[string]any }
		if err := json.Unmarshal([]byte(hear(t, c, "returnValue")), &reply); err != nil {
			t.Fatal(err)
		}
		return reply.Payload
	}
	open := func() string {
		t.Helper()
		p := ask("system.notifications/createAlert", map[string]any{
			"message": "Example", "buttons": []map[string]string{{"label": "OK"}},
		})
		id, ok := p["alertId"].(string)
		if p["returnValue"] != true || !ok || id == "" {
			t.Fatal("simulator failed to create an alert")
		}
		return id
	}
	first, second := open(), open()
	if err := s.Set(map[string]any{"dismiss_alert": "missing"}); err == nil {
		t.Fatal("viewer dismissed an unknown alert")
	}
	if got := s.State().Alerts; len(got) != 2 {
		t.Fatal("unknown dismissal changed open alerts")
	}
	if err := s.Set(map[string]any{"dismiss_alert": second}); err != nil {
		t.Fatal(err)
	}
	if got := s.State().Alerts; len(got) != 1 || got[0].ID != first {
		t.Fatal("viewer did not dismiss exactly the requested alert")
	}
	p := ask("system.notifications/closeAlert", map[string]any{"alertId": second})
	if p["returnValue"] != false || p["errorCode"] != float64(-1) || p["errorText"] != "Alert already dismissed" || p["alertId"] != second {
		t.Errorf("missing explicit dismissal evidence: %v", p)
	}
	p = ask("system.notifications/closeAlert", map[string]any{"alertId": "missing"})
	if p["returnValue"] != false || p["errorText"] == "Alert already dismissed" || p["alertId"] != nil {
		t.Errorf("an unknown ID was reported as dismissed: %v", p)
	}
	if got := s.State().Alerts; len(got) != 1 || got[0].ID != first {
		t.Fatal("checking dismissal altered another alert")
	}
}
