package chat

import (
	"context"
	"errors"

	"github.com/Higangssh/homebutler/internal/mcp"
)

// ForMCP is a as the MCP server asks it.
func (a *Asker) ForMCP() mcp.Approver { return mcpApprover{a} }

type mcpApprover struct{ asker *Asker }

func (m mcpApprover) Ask(ctx context.Context, q mcp.ApprovalQuestion) (mcp.Approval, error) {
	ap, err := m.asker.Ask(ctx, Question(q))
	if err != nil {
		return nil, notApproved(err)
	}
	return mcpApproval{ap}, nil
}

type mcpApproval struct{ *Approval }

func (m mcpApproval) Start() (mcp.Call, error) {
	call, err := m.Approval.Start()
	if err != nil {
		return mcp.Call{}, notApproved(err)
	}
	return call, nil
}

// notApproved is err in the words the agent is told.
func notApproved(err error) error {
	var no *Unapproved
	if !errors.As(err, &no) {
		return err
	}
	out := &mcp.NotApproved{Status: mcp.ApprovalUnavailable, Reason: no.Reason, Until: no.Until}
	switch no.Status {
	case AskDeclined:
		out.Status = mcp.ApprovalDeclined
	case AskExpired:
		out.Status = mcp.ApprovalExpired
	case AskBusy:
		out.Status = mcp.ApprovalBusy
	case AskWithdrawn:
		out.Reason = "the client that asked had gone before they answered"
	case AskRefused:
		out.Reason = "this call cannot be shown to them whole: " + no.Reason
	}
	return out
}
