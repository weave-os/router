package translate

import "testing"

func TestToolResultErrorText(t *testing.T) {
	tests := []struct {
		name    string
		isError bool
		text    string
		want    string
	}{
		{
			name:    "error with text",
			isError: true,
			text:    "something failed",
			want:    "[tool error] something failed",
		},
		{
			name:    "error with empty text",
			isError: true,
			text:    "",
			want:    "[tool error] The tool call failed and returned no output.",
		},
		{
			name:    "no error with text",
			isError: false,
			text:    "success output",
			want:    "success output",
		},
		{
			name:    "no error with empty text",
			isError: false,
			text:    "",
			want:    "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := toolResultErrorText(tt.isError, tt.text)
			if got != tt.want {
				t.Fatalf("toolResultErrorText(%v, %q) = %q, want %q", tt.isError, tt.text, got, tt.want)
			}
		})
	}
}
