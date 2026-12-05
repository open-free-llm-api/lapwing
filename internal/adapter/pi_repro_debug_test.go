package adapter

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"

	"github.com/open-free-llm-api/lapwing/internal/model"
)

func TestDebugPiRepro(t *testing.T) {
	b, err := os.ReadFile("/tmp/pi_repro.json")
	if err != nil {
		t.Skip(err)
	}
	var req model.CodexRequest
	if err := json.Unmarshal(b, &req); err != nil {
		t.Fatal(err)
	}
	sub := append([]model.ChatMessage{{Role: "user", Content: "start"}}, req.Messages[161:]...)
	req.Messages = sub
	gReq, _ := BuildGeminiRequestForProvider(req, "gemini-3.8-flash", true, "gcp")
	out, _ := json.MarshalIndent(gReq, "", "  ")
	fmt.Println(string(out))
}
