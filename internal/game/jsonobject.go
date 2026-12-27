package game

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strconv"
)

// jsonObject is a JSON object read member by member: the keys in the order
// the file has them, each value as the bytes it was written with. The
// back-office edits the config tables through it, so a save changes the
// members it means to and nothing else: no field the game doesn't know is
// lost, no row is re-encoded from a Go struct, and a table nobody edited
// comes back byte for byte.
type jsonObject struct {
	members []jsonMember
	// what surrounded the object in the file (the tables have no trailing
	// newline, but one that has stays)
	prefix, suffix []byte
}

type jsonMember struct {
	key string
	raw json.RawMessage
}

// parseJSONObject reads the one object data holds.
func parseJSONObject(data []byte) (*jsonObject, error) {
	trimmed := bytes.TrimSpace(data)
	start := bytes.Index(data, trimmed)
	object := &jsonObject{prefix: data[:start], suffix: data[start+len(trimmed):]}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return nil, errors.New("not a JSON object")
	}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		key, ok := token.(string)
		if !ok {
			return nil, errors.New("not a JSON object")
		}
		var raw json.RawMessage
		if err := decoder.Decode(&raw); err != nil {
			return nil, err
		}
		object.members = append(object.members, jsonMember{key: key, raw: raw})
	}
	if token, err := decoder.Token(); err != nil || token != json.Delim('}') {
		return nil, errors.New("not a JSON object")
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("data after the JSON object")
	}
	return object, nil
}

// index is the position of key, -1 without it.
func (object *jsonObject) index(key string) int {
	for i, member := range object.members {
		if member.key == key {
			return i
		}
	}
	return -1
}

// get is key's value.
func (object *jsonObject) get(key string) (json.RawMessage, bool) {
	if i := object.index(key); i >= 0 {
		return object.members[i].raw, true
	}
	return nil, false
}

// set replaces key's value where it is, or adds it at the end.
func (object *jsonObject) set(key string, raw json.RawMessage) {
	if i := object.index(key); i >= 0 {
		object.members[i].raw = raw
		return
	}
	object.members = append(object.members, jsonMember{key: key, raw: raw})
}

// remove drops key, and says whether it was there.
func (object *jsonObject) remove(key string) bool {
	i := object.index(key)
	if i < 0 {
		return false
	}
	object.members = append(object.members[:i], object.members[i+1:]...)
	return true
}

// jsonKey is key as JSON text (no HTML escaping: the tables have none).
func jsonKey(key string) []byte {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.Encode(key)
	return bytes.TrimRight(buffer.Bytes(), "\n")
}

// bytes is the object as JSON: compact, members in order.
func (object *jsonObject) bytes() []byte {
	var buffer bytes.Buffer
	buffer.Write(object.prefix)
	buffer.WriteByte('{')
	for i, member := range object.members {
		if i > 0 {
			buffer.WriteByte(',')
		}
		buffer.Write(jsonKey(member.key))
		buffer.WriteByte(':')
		buffer.Write(member.raw)
	}
	buffer.WriteByte('}')
	buffer.Write(object.suffix)
	return buffer.Bytes()
}

// idKey is a table's key of id.
func idKey(id uint32) string {
	return strconv.FormatUint(uint64(id), 10)
}

// compactJSON is raw without the whitespace between its tokens.
func compactJSON(raw []byte) []byte {
	var buffer bytes.Buffer
	if json.Compact(&buffer, raw) != nil {
		return bytes.TrimSpace(raw)
	}
	return buffer.Bytes()
}
