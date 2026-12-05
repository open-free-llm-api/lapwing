package trace

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestRedaction(t *testing.T) {
	err := Redact(errors.New("url?key=a%2Bb token=a+b"), "a+b", "")
	if strings.Contains(err.Error(), "a+b") || strings.Contains(err.Error(), "a%2Bb") {
		t.Fatal(err)
	}
	if Redact(nil, "key") != nil {
		t.Fatal("nil changed")
	}
}
func TestRequestIDs(t *testing.T) {
	a := NewContext(context.Background())
	b := NewContext(context.Background())
	if ID(a) == "" || ID(a) == ID(b) {
		t.Fatal("invalid IDs")
	}
}
