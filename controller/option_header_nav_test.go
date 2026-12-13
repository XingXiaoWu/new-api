package controller

import "testing"

func TestValidCustomNavTabs(t *testing.T) {
	for _, tc := range []struct {
		name string
		config string
		valid bool
	}{
		{"legacy options", `{"pricing":{"enabled":true}}`, true},
		{"custom tabs", `{"customTabs":[{"id":"docs","title":"Docs","type":"link","content":"https://example.com/docs"},{"id":"welcome","title":"Welcome","type":"html","content":"<p>Hello</p>"},{"id":"report","title":"Report","type":"iframe","content":"https://example.com/report"}]}`, true},
		{"empty title", `{"customTabs":[{"id":"one","title":" ","type":"html","content":"<p>Hello</p>"}]}`, false},
		{"invalid iframe URL", `{"customTabs":[{"id":"one","title":"One","type":"iframe","content":"about:blank"}]}`, false},
		{"duplicate IDs", `{"customTabs":[{"id":"one","title":"One","type":"html","content":"Hello"},{"id":"one","title":"Two","type":"html","content":"Hi"}]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := validCustomNavTabs(tc.config); got != tc.valid {
				t.Errorf("validCustomNavTabs() = %t, want %t", got, tc.valid)
			}
		})
	}
}
