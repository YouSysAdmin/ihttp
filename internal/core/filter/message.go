package filter

import (
	"strconv"
	"strings"
)

// Message is one WebSocket message on its way through the proxy.
type Message struct {
	// Direction is "out" for what the client sent, "in" for what the
	// server did.
	Direction string

	// Opcode is "text" or "binary".
	Opcode  string
	Payload []byte
}

// MessageSubject is a message with the handshake of its connection
// behind it, so a query can say which connection as well as what was
// said on it. It adds ws.direction, ws.opcode, ws.payload and ws.size to
// the req.* keys, and answers no res.* key and none of what the log
// counts.
//
// A subject of its own because the log does not read the messages when
// it runs a query: there these keys stay unknown, and a query that names
// one is refused rather than finding nothing.
type MessageSubject struct {
	HTTPSubject
	Msg Message
}

// Field implements Subject.
func (s MessageSubject) Field(key string) (string, bool) {
	switch key {
	case "ws.direction":
		return s.Msg.Direction, true
	case "ws.opcode":
		return s.Msg.Opcode, true
	case "ws.payload":
		return string(s.Msg.Payload), true
	case "ws.size":
		return strconv.Itoa(len(s.Msg.Payload)), true
	}

	if !strings.HasPrefix(key, "req.") {
		return "", false
	}

	return s.HTTPSubject.Field(key)
}

// Exists implements Subject.
func (s MessageSubject) Exists(key string) (bool, bool) {
	if v, ok := s.Field(key); ok {
		return v != "", true
	}

	if !strings.HasPrefix(key, "req.") {
		return false, false
	}

	return s.HTTPSubject.Exists(key)
}

// Text implements Subject: a bare word searches the message and the
// address it goes to, not the headers of a handshake long past.
func (s MessageSubject) Text() []string {
	return []string{string(s.Msg.Payload), s.urlString()}
}
