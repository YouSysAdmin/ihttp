package intercept

import (
	"time"

	"github.com/yousysadmin/ihttp/internal/core/httpmsg"
)

// Kind says what is waiting: a half of an exchange, or a message of a
// WebSocket connection.
type Kind string

// The kinds.
const (
	KindRequest  Kind = "request"
	KindResponse Kind = "response"
	KindMessage  Kind = "message"
)

// Item is one waiting exchange as the console sees it. Request is always
// set - for a waiting response it is the request that produced it - and
// Response only for KindResponse. For a message Request is the handshake,
// Message is what was said, and EntryID the log entry of the connection:
// one connection has many messages, so ID is the message's own.
type Item struct {
	ID         string    `json:"id"`
	Kind       Kind      `json:"kind"`
	ReceivedAt time.Time `json:"received_at"`
	Request    *Request  `json:"request"`
	Response   *Response `json:"response,omitzero"`
	EntryID    string    `json:"entry_id,omitempty"`
	Message    *Message  `json:"message,omitzero"`
}

// Message is the WebSocket message of an Item.
type Message struct {
	Direction     string       `json:"direction"`
	Opcode        string       `json:"opcode"`
	Payload       httpmsg.Body `json:"payload"`
	PayloadBinary bool         `json:"payload_binary"`
	PayloadSize   int          `json:"payload_size"`
}

// Request is the request half of an Item.
type Request struct {
	Method     string          `json:"method"`
	URL        string          `json:"url"`
	Proto      string          `json:"proto"`
	Headers    httpmsg.Headers `json:"headers"`
	Body       httpmsg.Body    `json:"body"`
	BodyBinary bool            `json:"body_binary"`
	BodySize   int             `json:"body_size"`
}

// Response is the response half of an Item.
type Response struct {
	Proto      string          `json:"proto"`
	StatusCode int             `json:"status_code"`
	Status     string          `json:"status"`
	Headers    httpmsg.Headers `json:"headers"`
	Trailers   httpmsg.Headers `json:"trailers,omitempty"`
	Body       httpmsg.Body    `json:"body"`
	BodyBinary bool            `json:"body_binary"`
	BodySize   int             `json:"body_size"`
}

// ForwardRequest is the body of POST /api/intercept/requests/{id}/forward.
// Every field is optional and an absent one keeps the original. Body is
// kept when null or absent and REPLACED when "" - a binary body the
// console cannot edit is sent as null so it goes through untouched.
type ForwardRequest struct {
	Method  string          `json:"method"`
	URL     string          `json:"url"`
	Headers httpmsg.Headers `json:"headers"`
	Body    httpmsg.Body    `json:"body"`

	// InterceptResponse overrides the project setting for this one
	// exchange: true holds the response, false lets it through.
	InterceptResponse *bool `json:"intercept_response"`
}

// ForwardResponse is the body of POST /api/intercept/responses/{id}/forward.
type ForwardResponse struct {
	StatusCode int             `json:"status_code"`
	Status     string          `json:"status"`
	Headers    httpmsg.Headers `json:"headers"`
	Body       httpmsg.Body    `json:"body"`
}

// ForwardMessage is the body of POST /api/intercept/messages/{id}/forward.
// Payload is kept when null or absent, as Body is above.
type ForwardMessage struct {
	Payload httpmsg.Body `json:"payload"`
}

// ListResponse is the body of GET /api/intercept/items.
type ListResponse struct {
	Items []Item `json:"items"`
}

// ItemResponse wraps one item.
type ItemResponse struct {
	Item Item `json:"item"`
}
