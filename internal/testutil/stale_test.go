package testutil

import (
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
)

func TestStaleContainerSelection(t *testing.T) {
	now := time.Unix(10000, 0)
	for _, tc := range []struct {
		name   string
		age    time.Duration
		labels map[string]string
		want   bool
	}{
		{"owned and expired", time.Hour + time.Second, map[string]string{testContainerLabel: testContainerOwner}, true},
		{"unlabeled", 2 * time.Hour, nil, false},
		{"other project", 2 * time.Hour, map[string]string{testContainerLabel: "other"}, false},
		{"exactly one hour", time.Hour, map[string]string{testContainerLabel: testContainerOwner}, false},
		{"new", time.Minute, map[string]string{testContainerLabel: testContainerOwner}, false},
		{"missing creation time", 10000 * time.Second, map[string]string{testContainerLabel: testContainerOwner}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			item := container.Summary{Created: now.Add(-tc.age).Unix(), Labels: tc.labels}
			if got := isStaleTestContainer(item, now); got != tc.want {
				t.Fatalf("stale=%v want=%v", got, tc.want)
			}
		})
	}
}
