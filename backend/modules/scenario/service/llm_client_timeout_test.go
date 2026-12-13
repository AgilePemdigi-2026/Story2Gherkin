package service

import (
	"testing"
	"time"
)

const testAIKey = "secret-key-at-least-32-characters-long"

func TestLLMClientTimeoutDefaultsBelowProxy(t *testing.T) {
	t.Setenv("AI_SERVICE_TIMEOUT_SECONDS", "")
	client, err := NewLLMClient("http://ai-service:8001", testAIKey)
	if err != nil {
		t.Fatal(err)
	}
	if client.client.Timeout != DefaultAIServiceTimeout {
		t.Errorf("timeout = %v; want %v", client.client.Timeout, DefaultAIServiceTimeout)
	}
}

func TestLLMClientTimeoutFromEnv(t *testing.T) {
	t.Setenv("AI_SERVICE_TIMEOUT_SECONDS", "200")
	client, err := NewLLMClient("http://ai-service:8001", testAIKey)
	if err != nil {
		t.Fatal(err)
	}
	if client.client.Timeout != 200*time.Second {
		t.Errorf("timeout = %v; want 200s", client.client.Timeout)
	}
}

func TestLLMClientRejectsInvalidTimeout(t *testing.T) {
	for _, value := range []string{"0", "-5", "abc", "1.5", "291"} {
		t.Run(value, func(t *testing.T) {
			t.Setenv("AI_SERVICE_TIMEOUT_SECONDS", value)
			if _, err := NewLLMClient("http://ai-service:8001", testAIKey); err == nil {
				t.Errorf("AI_SERVICE_TIMEOUT_SECONDS=%q must be rejected", value)
			}
		})
	}
}
