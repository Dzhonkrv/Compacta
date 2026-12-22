package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

type Info struct {
	Path   string  `json:"path"`
	Name   string  `json:"name"`
	Size   int64   `json:"size"`
	Dur    float64 `json:"dur"`
	Res    string  `json:"res"`
	TenBit bool    `json:"-"`
}

type Opts struct {
	Mode   string `json:"mode"`   // max | bal | small
	Compat bool   `json:"compat"` // H.264
	GPU    bool   `json:"gpu"`
}

var ffmpegPath = "ffmpeg"
var reDur = regexp.MustCompile(`Duration: (\d+):(\d+):(\d+\.\d+)`)
var reRes = regexp.MustCompile(`Video: .*?[ ,](\d{2,5}x\d{2,5})`)

func command(ctx context.Context, args ...string) *exec.Cmd {
	c := exec.CommandContext(ctx, ffmpegPath, args...)
	hide(c)
	return c
}

func probe(path string) (Info, error) {
	st, err := os.Stat(path)
	if err != nil {
		return Info{}, err
	}
	out, _ := command(context.Background(), "-hide_banner", "-i", path).CombinedOutput()
	s := string(out)
	in := Info{Path: path, Name: filepath.Base(path), Size: st.Size()}
	m := reRes.FindStringSubmatch(s)
	if m == nil {
		return in, errors.New("no parece un video: " + in.Name)
	}
	in.Res = m[1]
	in.TenBit = strings.Contains(s, "p10le")
	if d := reDur.FindStringSubmatch(s); d != nil {
		h, _ := strconv.ParseFloat(d[1], 64)
		mi, _ := strconv.ParseFloat(d[2], 64)
		se, _ := strconv.ParseFloat(d[3], 64)
		in.Dur = h*3600 + mi*60 + se
	}
	return in, nil
}

var gpuCache = map[string]string{}

// gpuEncoder returns the first hardware encoder that really works on this PC.
func gpuEncoder(codec string) string {
	if v, ok := gpuCache[codec]; ok {
		return v
	}
	found := ""
	for _, v := range []string{"_nvenc", "_amf", "_qsv"} {
		e := codec + v
		if command(context.Background(), "-v", "error", "-f", "lavfi", "-i", "color=s=640x360:d=0.2", "-pix_fmt", "yuv420p", "-c:v", e, "-f", "null", "-").Run() == nil {
			found = e
			break
		}
	}
	gpuCache[codec] = found
	return found
}

func videoArgs(in Info, o Opts) (args []string, label string) {
	codec, crf := "libx265", map[string]int{"max": 20, "bal": 24, "small": 28}
	hw := "hevc"
	if o.Compat {
		codec, crf = "libx264", map[string]int{"max": 18, "bal": 22, "small": 26}
		hw = "h264"
	}
	q, ok := crf[o.Mode]
	if !ok {
		q = crf["bal"]
	}
	qs := strconv.Itoa(q)
	ten := in.TenBit && !o.Compat
	enc := ""
	if o.GPU {
		enc = gpuEncoder(hw)
	}
	pix := "yuv420p"
	if ten {
		pix = "yuv420p10le"
		if enc != "" {
			pix = "p010le"
		}
	}
	switch {
	case strings.HasSuffix(enc, "_nvenc"):
		args = []string{"-c:v", enc, "-preset", "p6", "-rc", "vbr", "-cq", strconv.Itoa(q + 3), "-b:v", "0"}
		label = "Tarjeta NVIDIA"
	case strings.HasSuffix(enc, "_amf"):
		args = []string{"-c:v", enc, "-quality", "quality", "-rc", "cqp", "-qp_i", qs, "-qp_p", strconv.Itoa(q + 2)}
		label = "Tarjeta AMD"
	case strings.HasSuffix(enc, "_qsv"):
		args = []string{"-c:v", enc, "-preset", "slow", "-global_quality", qs}
		label = "Gráfica Intel"
	default:
		preset := "medium"
		if o.Mode == "small" {
			preset = "slow"
		}
		args = []string{"-c:v", codec, "-preset", preset, "-crf", qs}
		label = "Procesador"
	}
	args = append(args, "-pix_fmt", pix)
	if !o.Compat {
		args = append(args, "-tag:v", "hvc1")
	}
	return args, label
}

func freeName(src string) string {
	base := strings.TrimSuffix(src, filepath.Ext(src)) + "_comprimido"
	out := base + ".mp4"
	for i := 2; ; i++ {
		if _, err := os.Stat(out); os.IsNotExist(err) {
			return out
		}
		out = fmt.Sprintf("%s_%d.mp4", base, i)
	}
}

type Result struct {
	Out    string `json:"out"`
	Size   int64  `json:"size"`
	Bigger bool   `json:"bigger"`
}

func compress(ctx context.Context, in Info, o Opts, progress func(pct, speed float64, engine string)) (Result, error) {
	out := freeName(in.Path)
	tmp, err := os.CreateTemp(filepath.Dir(out), "compacta-*.part.mp4")
	if err != nil {
		return Result{}, errors.New("no se puede escribir en la carpeta del video")
	}
	part := tmp.Name()
	tmp.Close()
	defer os.Remove(part)

	vargs, engine := videoArgs(in, o)
	run := func(audio []string) error {
		args := []string{"-y", "-v", "error", "-nostats", "-progress", "pipe:1", "-i", in.Path,
			"-map", "0:V:0", "-map", "0:a?", "-map_metadata", "0",
			"-vf", "crop=trunc(iw/2)*2:trunc(ih/2)*2", "-fps_mode", "passthrough"}
		args = append(args, vargs...)
		args = append(args, audio...)
		args = append(args, "-movflags", "+faststart", part)
		c := command(ctx, args...)
		pipe, err := c.StdoutPipe()
		if err != nil {
			return err
		}
		var errb tail
		c.Stderr = &errb
		if err := c.Start(); err != nil {
			return err
		}
		sc := bufio.NewScanner(pipe)
		var pct, speed float64
		for sc.Scan() {
			k, v, _ := strings.Cut(sc.Text(), "=")
			switch k {
			case "out_time_us":
				if us, e := strconv.ParseFloat(v, 64); e == nil && in.Dur > 0 {
					pct = min(99.5, max(0, us/1e4/in.Dur))
				}
			case "speed":
				speed, _ = strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(v), "x"), 64)
			case "progress":
				progress(pct, speed, engine)
			}
		}
		io.Copy(io.Discard, pipe)
		if err := c.Wait(); err != nil {
			return fmt.Errorf("el motor de video falló: %s", strings.TrimSpace(string(errb)))
		}
		return nil
	}
	err = run([]string{"-c:a", "copy"}) // audio untouched
	if err != nil && ctx.Err() == nil {
		err = run([]string{"-c:a", "aac", "-b:a", "192k"})
	}
	if ctx.Err() != nil {
		return Result{}, errors.New("cancelado")
	}
	if err != nil {
		return Result{}, err
	}
	st, err := os.Stat(part)
	if err != nil {
		return Result{}, err
	}
	if st.Size() >= in.Size {
		return Result{Size: st.Size(), Bigger: true}, nil
	}
	out = freeName(in.Path)
	if err := os.Rename(part, out); err != nil {
		return Result{}, err
	}
	return Result{Out: out, Size: st.Size()}, nil
}

type tail []byte

func (t *tail) Write(p []byte) (int, error) {
	*t = append(*t, p...)
	if len(*t) > 600 {
		*t = (*t)[len(*t)-600:]
	}
	return len(p), nil
}
