package api

import "testing"

func TestPictureContentType(t *testing.T) {
	tests := map[string]struct{ picture, want string }{
		"jpeg":         {"\xff\xd8\xff\xe0", "image/jpeg"},
		"png":          {"\x89PNG\r\n\x1a\n", "image/png"},
		"unrecognised": {"<html>", "image/jpeg"},
		"empty":        {"", "image/jpeg"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := pictureContentType([]byte(tt.picture)); got != tt.want {
				t.Errorf("expected %q, got %q", tt.want, got)
			}
		})
	}
}
