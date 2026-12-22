package main

import (
	"context"
	"os/exec"
	"testing"
)

func TestCompress(t *testing.T) {
	d := t.TempDir()
	src := d + "/grabación de prueba.mkv"
	if out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc2=s=1201x801:r=60:d=4", "-f", "lavfi", "-i", "sine=d=4", "-f", "lavfi", "-i", "sine=f=600:d=4",
		"-map", "0", "-map", "1", "-map", "2", "-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv444p", "-crf", "8", "-c:a", "aac", src).CombinedOutput(); err != nil {
		t.Fatal(string(out))
	}
	in, err := probe(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range []Opts{{Mode: "max"}, {Mode: "bal"}, {Mode: "small"}, {Mode: "bal", Compat: true}, {Mode: "bal", GPU: true}} {
		n, last := 0, 0.0
		r, err := compress(context.Background(), in, o, func(p, s float64, e string) { n++; last = p })
		if err != nil {
			t.Fatal(err)
		}
		a, _ := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=codec_name,width,height,r_frame_rate", "-of", "csv=p=0", r.Out).Output()
		q := []byte{}
		if r.Out != "" {
			q, _ = exec.Command("ffmpeg", "-hide_banner", "-i", r.Out, "-i", src, "-lavfi", "[0:v]crop=1200:800,format=yuv420p[a];[1:v]crop=1200:800:0:0,format=yuv420p[b];[a][b]ssim", "-f", "null", "-").CombinedOutput()
		}
		s := string(q)
		if i := len(s) - 90; i > 0 {
			s = s[i:]
		}
		t.Logf("%+v: %d -> %d progress=%d/%.0f\n%s%s", o, in.Size, r.Size, n, last, a, s)
	}
	ctx, c := context.WithCancel(context.Background())
	c()
	if _, err := compress(ctx, in, Opts{Mode: "bal"}, func(float64, float64, string) {}); err == nil {
		t.Fatal("cancel ignored")
	}
}
