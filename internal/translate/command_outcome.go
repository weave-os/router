package translate

type CommandKind string

const (
	CommandWeaveSubagents CommandKind = "weave_subagents"
	CommandForceModel     CommandKind = "force_model"
	CommandRouterSession  CommandKind = "router_session"
	CommandRouterHelp     CommandKind = "router_help"
	CommandListModels     CommandKind = "list_models"
	CommandRouterFeedback CommandKind = "router_feedback"
)

type CommandDisposition string

const (
	CommandAccepted CommandDisposition = "accepted"
	CommandRejected CommandDisposition = "rejected"
)

type PinTransition string

const (
	PinUnchanged PinTransition = "unchanged"
	PinApplied   PinTransition = "applied"
	PinCleared   PinTransition = "cleared"
)

type CommandPin struct {
	Transition PinTransition `json:"transition"`
	Model      string        `json:"model,omitempty"`
	Provider   string        `json:"provider,omitempty"`
	Effort     string        `json:"effort,omitempty"`
}

type CommandOutcome struct {
	Version     int                `json:"version"`
	ID          string             `json:"id"`
	Command     CommandKind        `json:"command"`
	Disposition CommandDisposition `json:"disposition"`
	Pin         CommandPin         `json:"pin"`
}
