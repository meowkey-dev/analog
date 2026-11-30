// Package client is a typed HTTP client for the Analog API.
//
// Shapes follow contracts/openapi.json. This is the only place the MCP server and
// the CLI talk to the API: SPEC §4 says neither may contain business logic, so this
// package does transport, config and error mapping and nothing else.
//
// It is deliberately not under internal/: third parties import it.
package client

// DefaultURL is the address contracts/openapi.json advertises.
const DefaultURL = "http://127.0.0.1:8787"

// Node and Edge stay free-form maps. A JSON Canvas node carries arbitrary sp_* keys
// and anything else the canvas format grows, and a client that dropped them on the
// way through would be worse than useless.
type (
	Node = map[string]any
	Edge = map[string]any
)

type Canvas struct {
	Nodes []Node `json:"nodes"`
	Edges []Edge `json:"edges"`
}

type Counts struct {
	Cards           int `json:"cards"`
	Links           int `json:"links"`
	OpenAnnotations int `json:"open_annotations"`
}

type Space struct {
	ID           string `json:"id"`
	Slug         string `json:"slug"`
	Title        string `json:"title"`
	RevisionMode string `json:"revision_mode"`
	Seq          int64  `json:"seq"`
	CreatedAt    string `json:"created_at"`
	Counts       Counts `json:"counts"`
}

type Annotation struct {
	ID        string `json:"id"`
	CardID    string `json:"card_id"`
	CardTitle string `json:"card_title"`
	// Branch mode only; absent while the card is current.
	CardSupersededBy string `json:"card_superseded_by,omitempty"`
	CardRev          int64  `json:"card_rev"`
	Selector         any    `json:"selector"`
	Body             string `json:"body"`
	Motivation       string `json:"motivation"`
	Creator          string `json:"creator"`
	CreatorKind      string `json:"creator_kind"`
	Resolved         bool   `json:"resolved"`
	ResolvedReply    any    `json:"resolved_reply"`
	Stale            bool   `json:"stale"`
	CreatedAt        string `json:"created_at"`
}

type Event struct {
	Seq       int64          `json:"seq"`
	TS        string         `json:"ts"`
	Type      string         `json:"type"`
	SubjectID string         `json:"subject_id"`
	Actor     string         `json:"actor"`
	ActorKind string         `json:"actor_kind"`
	Payload   map[string]any `json:"payload,omitempty"`
}

type EventPage struct {
	Events []Event `json:"events"`
	Cursor int64   `json:"cursor"`
}

type Feedback struct {
	Cursor      int64            `json:"cursor"`
	Annotations []Annotation     `json:"annotations"`
	Replies     []map[string]any `json:"replies"`
	// Absent from servers before contract 0.9.0, which decodes as nil.
	Notifications []Notification `json:"notifications"`
	// Absent from servers before contract 0.10.0, which decodes as nil.
	Mail         []Mail           `json:"mail"`
	CardsEdited  []map[string]any `json:"cards_edited"`
	CardsDeleted []map[string]any `json:"cards_deleted"`
	CardsMoved   []map[string]any `json:"cards_moved"`
	LinksAdded   []map[string]any `json:"links_added"`
	LinksRemoved []map[string]any `json:"links_removed"`
	Summary      string           `json:"summary"`
}

// Notification is one "look now", from Notify or in Feedback.Notifications.
type Notification struct {
	ID        string   `json:"id"`
	Seq       int64    `json:"seq"`
	To        []string `json:"to"`
	Actor     string   `json:"actor"`
	ActorKind string   `json:"actor_kind"`
	SentAt    string   `json:"sent_at"`
}

// Cursor is how far one actor has read a space through GetFeedback.
type Cursor struct {
	Actor string `json:"actor"`
	Seq   int64  `json:"seq"`
}

// Mail is one message in a space's per-board mailbox.
type Mail struct {
	ID        string  `json:"id"`
	From      string  `json:"from"`
	FromKind  string  `json:"from_kind"`
	To        string  `json:"to"`
	CardID    *string `json:"card_id"`
	CardTitle *string `json:"card_title"`
	Body      string  `json:"body"`
	CreatedAt string  `json:"created_at"`
	Read      bool    `json:"read"`
	ReadAt    *string `json:"read_at"`
}

// MailPage is one chronological page of mailbox history plus backward paging info.
type MailPage struct {
	Mail       []Mail  `json:"mail"`
	HasMore    bool    `json:"has_more"`
	NextBefore *string `json:"next_before"`
}

// MailNotifyResult reports who was woken and who was skipped by NotifyMail.
type MailNotifyResult struct {
	Notified     []string      `json:"notified"`
	Skipped      []string      `json:"skipped"`
	Notification *Notification `json:"notification"`
}

// Participant is an actor known to have mutated or read a space.
type Participant struct {
	Actor     string  `json:"actor"`
	ActorKind *string `json:"actor_kind"`
}

// CardDraft is the friendly card body. Omitted x/y mean "the server places it".
type CardDraft struct {
	Title   string         `json:"title"`
	Content string         `json:"content"`
	Kind    string         `json:"kind,omitempty"`
	X       *float64       `json:"x,omitempty"`
	Y       *float64       `json:"y,omitempty"`
	Width   *float64       `json:"width,omitempty"`
	Height  *float64       `json:"height,omitempty"`
	Color   string         `json:"color,omitempty"`
	Meta    map[string]any `json:"meta,omitempty"`
}

type ImportResult struct {
	IDMap  map[string]string `json:"id_map"`
	Canvas Canvas            `json:"canvas"`
}

type Media struct {
	URL         string `json:"url"`
	ContentType string `json:"content_type"`
	Bytes       int    `json:"bytes"`
}

type Health struct {
	OK           bool   `json:"ok"`
	Service      string `json:"service"`
	Version      string `json:"version"`
	Release      string `json:"release"`
	MinClient    string `json:"min_client,omitempty"`
	UIOnly       bool   `json:"ui_only,omitempty"`
	AuthRequired bool   `json:"auth_required"`
}

type Identity struct {
	Authenticated bool   `json:"authenticated"`
	Actor         string `json:"actor"`
	ActorKind     string `json:"actor_kind"`
}
