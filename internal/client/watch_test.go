package client

import (
	"testing"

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
