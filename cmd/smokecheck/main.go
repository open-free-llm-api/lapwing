package main

import (
	"context"
	"flag"
	"fmt"
	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/model"
	"net/http"
	"net/url"
	"strings"
	"time"
)

func main() {
	timeout := flag.Duration("timeout", 120*time.Second, "per-request timeout")
	tokens := flag.Int("max-tokens", 512, "maximum output tokens")
	provider := flag.String("provider", "", "test only this provider")
	flag.Parse()
	cfg, err := config.LoadConfig("config.toml")
	if err != nil {
		panic(err)
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if cfg.ProxyURL != "" {
		u, _ := url.Parse(cfg.ProxyURL)
		tr.Proxy = http.ProxyURL(u)
	}
	client := &http.Client{Transport: tr, Timeout: *timeout}
	active := make(map[string]bool)
	for _, name := range cfg.ActiveProviders {
		active[name] = true
	}
	for _, p := range cfg.Providers {
		if !active[p.Name] {
			continue
		}
		if *provider != "" && p.Name != *provider {
			continue
		}
		if len(p.Models) == 0 {
			continue
		}
		a := adapter.NewRegistry()[p.Type]
		if a == nil {
			continue
		}
		for _, modelName := range p.Models {
			fmt.Printf("Testing %s model=%s...\n", p.Name, modelName)
			req := model.CodexRequest{Model: modelName, Messages: []model.ChatMessage{{Role: "user", Content: "Reply only OK."}}, MaxOutputTokens: *tokens}
			start := time.Now()
			res, err := a.Execute(context.Background(), client, p, modelName, req)
			if err != nil {
				msg := err.Error()
				if p.APIKey != "" {
					msg = strings.ReplaceAll(msg, p.APIKey, "[REDACTED]")
				}
				fmt.Printf("%s model=%s FAIL %s\n", p.Name, modelName, msg)
			} else if strings.TrimSpace(res.Text) == "" {
				fmt.Printf("%s model=%s INCOMPLETE empty final answer output_tokens=%d elapsed=%s\n", p.Name, modelName, res.OutputTokens, time.Since(start))
			} else {
				fmt.Printf("%s model=%s OK text=%q tools=%d elapsed=%s\n", p.Name, modelName, res.Text, len(res.ToolCalls), time.Since(start))
			}
		}
	}
}
