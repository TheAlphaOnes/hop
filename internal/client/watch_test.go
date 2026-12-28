package client

import (
	"slices"
	"testing"
	"time"

	"github.com/TheAlphaOnes/hop/internal/proto"
)

func TestWhatAMachineMaySay(t *testing.T) {
	good, bad := proto.Record{ID: "0123456789abcdef"}, proto.Record{ID: "x; rm -rf /"}
	state := trusted(&proto.Event{Type: proto.EventState, Sessions: []proto.Record{bad, good},
		Approvals: []proto.Approval{{ID: "`reboot`"}, {ID: "5b8e02c1"}}})
	if len(state.Sessions) != 1 || state.Sessions[0].ID != good.ID || len(state.Approvals) != 1 {
		t.Fatalf("%+v", state)
	}
	if empty := trusted(&proto.Event{Type: proto.EventState}); empty.Sessions == nil || empty.Approvals == nil {
		t.Fatalf("%+v", empty)
	}
	for _, e := range []*proto.Event{
		nil,
		{Type: "weather"},
		{Type: proto.EventStarted},
		{Type: proto.EventStarted, Session: &bad},
		{Type: proto.EventApproval, Approval: &proto.Approval{ID: "$(reboot)"}},
	} {
		if got := trusted(e); got != nil {
			t.Errorf("%+v passed", got)
		}
	}
	end := proto.Record{ID: good.ID, End: &proto.End{Message: "\x1b[2J"}}
	if got := trusted(&proto.Event{Type: proto.EventEnded, Session: &end}).Session.End.Message; got != "�[2J" {
		t.Errorf("%q", got)
	}
}

func TestWhatAWatchMissed(t *testing.T) {
	then := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	later := then.Add(time.Hour)
	run := func(id string, began time.Time) proto.Record {
		return proto.Record{ID: id, State: proto.StateRunning, Started: began}
	}
	over := func(id string, began, ended time.Time) proto.Record {
		return proto.Record{ID: id, State: proto.StateEnded, Started: began, Ended: &ended, End: &proto.End{}}
	}
	lost := func(id string, began time.Time) proto.Record {
		return proto.Record{ID: id, State: proto.StateLost, Started: began, End: &proto.End{Reason: proto.EndLost}}
	}
	for _, c := range []struct {
		name  string
		ended []proto.Record
		want  []string
	}{
		{"ended, and lost by a restart", []proto.Record{over("a", then, later), lost("b", then)}, []string{"state", "ended b", "ended a"}},
		{"began and ended", []proto.Record{over("a", then, later), over("b", then, later), over("new", later, later)}, []string{"state", "started new", "ended new", "ended b", "ended a"}},
		{"was told already, or was lost long ago", []proto.Record{over("a", then, later), over("b", then, later), over("told", then, then), lost("old", then.Add(-time.Hour))}, []string{"state", "ended b", "ended a"}},
		{"an old machine says nothing", nil, []string{"state", "ended a", "ended b"}},
	} {
		m := &memory{}
		m.take(&proto.Event{Type: proto.EventState, Time: then, Sessions: []proto.Record{run("a", then), run("told", then)}})
		b, told := run("b", then.Add(time.Second)), over("told", then, then)
		m.take(&proto.Event{Type: proto.EventStarted, Session: &b})
		m.take(&proto.Event{Type: proto.EventEnded, Session: &told})
		var got []string
		for _, e := range m.take(&proto.Event{Type: proto.EventState, Time: later, Ended: c.ended}) {
			s := e.Type
			if e.Session != nil {
				s += " " + e.Session.ID
			}
			got = append(got, s)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
