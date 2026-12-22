package main

import (
	"strings"
	"testing"
)

func TestTypeScriptIsNoVideo(t *testing.T) {
	nas := newTestNAS(t)
	packet := "\x47" + strings.Repeat("\x00", 187)
	nas.write("video/recording.ts", strings.Repeat(packet, 3))
	nas.write("code/index.ts", "export const answer = 42;\n")
	nas.write("code/index.d.ts", "export declare const answer: number;\n")
	for name, want := range map[string]string{"video/recording.ts": "video", "code/index.ts": "other", "code/index.d.ts": "other", "video/clip.mp4": "video"} {
		if got := fileType(nas.path(name)); got != want {
			t.Errorf("fileType(%s) = %s, want %s", name, got, want)
		}
	}
}
