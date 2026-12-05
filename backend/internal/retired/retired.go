// Package retired reads what an older client still sends after this version retired some of it: a key an earlier version wrote, in a
// document that is read strictly (an unknown key is refused), is dropped first, and the rest is read as before. It imports nothing of
// the server, so the in-cluster controller can use it as well as the HTTP handlers.
package retired

import (
	"bytes"
	"encoding/json"
	"strings"
)

// WithoutKeys returns data, a JSON object, without the keys at the dotted paths given ("a.b" is the key b of the object at a). Data
// that is not an object, or that holds none of the paths, is returned as it is.
func WithoutKeys(data []byte, paths ...string) []byte {
	var doc map[string]json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if dec.Decode(&doc) != nil || doc == nil {
		return data
	}
	dropped := false
	for _, p := range paths {
		dropped = withoutKey(doc, strings.Split(p, ".")) || dropped
	}
	if !dropped {
		return data
	}
	out, err := json.Marshal(doc)
	if err != nil {
		return data
	}
	return out
}

func withoutKey(doc map[string]json.RawMessage, path []string) bool {
	raw, ok := doc[path[0]]
	if !ok {
		return false
	}
	if len(path) == 1 {
		delete(doc, path[0])
		return true
	}
	var inner map[string]json.RawMessage
	if json.Unmarshal(raw, &inner) != nil || inner == nil || !withoutKey(inner, path[1:]) {
		return false
	}
	b, err := json.Marshal(inner)
	if err != nil {
		return false
	}
	doc[path[0]] = b
	return true
}
