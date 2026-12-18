package config

import (
	"os"
	"strings"
)

func loadDotEnv() {
	data, err := os.ReadFile(".env")
	if err != nil {
		return
	}
	ApplyDotEnvBytes(data)
}

func ApplyDotEnvBytes(data []byte) {
	lines := strings.Split(string(data), "\n")
	for _, rawLine := range lines {
		key, val, ok := parseDotEnvLine(rawLine)
		if !ok {
			continue
		}
		if _, exists := os.LookupEnv(key); !exists {
			_ = os.Setenv(key, val)
		}
	}
}

func parseDotEnvLine(rawLine string) (string, string, bool) {
	line := strings.TrimSpace(strings.TrimSuffix(rawLine, "\r"))
	if line == "" || strings.HasPrefix(line, "#") {
		return "", "", false
	}
	idx := strings.IndexByte(line, '=')
	if idx <= 0 {
		return "", "", false
	}
	key := strings.TrimSpace(line[:idx])
	val := strings.TrimSpace(line[idx+1:])
	val = strings.TrimPrefix(val, `"`)
	val = strings.TrimSuffix(val, `"`)
	val = strings.TrimPrefix(val, `'`)
	val = strings.TrimSuffix(val, `'`)
	if key == "" {
		return "", "", false
	}
	return key, val, true
}
