package main

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type integrationAPIError struct{ status int }

func (e integrationAPIError) Error() string { return fmt.Sprintf("integration returned %d", e.status) }

func integrationHTTPClient() *http.Client {
	return &http.Client{
		Timeout: 8 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func integrationCredential(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if len(value) < 8 || len(value) > 512 {
		return "", errors.New("credential has an invalid length")
	}
	for _, char := range value {
		if unicode.IsSpace(char) || unicode.IsControl(char) {
			return "", errors.New("credential contains whitespace or control characters")
		}
	}
	return value, nil
}

func integrationText(raw string, limit int) string {
	value := strings.Map(func(char rune) rune {
		if unicode.IsControl(char) {
			return ' '
		}
		return char
	}, strings.TrimSpace(raw))
	value = strings.Join(strings.Fields(value), " ")
	if utf8.RuneCountInString(value) <= limit {
		return value
	}
	runes := []rune(value)
	return string(runes[:limit])
}

func staleIntegrationStatus(updatedAt, lastAttempt time.Time, lastError string, hasData bool, maxAge time.Duration) string {
	if lastError == "reauthorize" {
		return "reauthorize"
	}
	if lastError != "" {
		if hasData {
			return "stale"
		}
		return "offline"
	}
	if updatedAt.IsZero() {
		return "loading"
	}
	if maxAge > 0 && time.Since(updatedAt) > maxAge || !lastAttempt.IsZero() && lastAttempt.After(updatedAt) {
		if hasData {
			return "stale"
		}
		return "offline"
	}
	return "live"
}
