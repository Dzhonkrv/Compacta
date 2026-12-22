package main

import (
	"bytes"
	"compress/gzip"
	"context"
	_ "embed"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unicode/utf16"
	"unsafe"

	webview2 "github.com/jchv/go-webview2"
)

//go:embed ffmpeg.exe.gz
var ffmpegGz []byte

//go:embed ui.html
var uiHTML string

//go:embed three.min.js
var threeJS string

var (
	user32     = syscall.NewLazyDLL("user32.dll")
	comdlg32   = syscall.NewLazyDLL("comdlg32.dll")
	messageBox = user32.NewProc("MessageBoxW")
	getOpen    = comdlg32.NewProc("GetOpenFileNameW")
)

func hide(c *exec.Cmd) {
	// no console window, below-normal priority so games and the PC stay responsive
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000 | 0x00004000}
}

func alert(msg string) {
	t, _ := syscall.UTF16PtrFromString("Compacta")
	m, _ := syscall.UTF16PtrFromString(msg)
	messageBox.Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), 0x10)
}

type openFileName struct {
	size                       uint32
	owner, instance            uintptr
	filter, customFilter       *uint16
	maxCustFilter, filterIndex uint32
	file                       *uint16
	maxFile                    uint32
	fileTitle                  *uint16
	maxFileTitle               uint32
	initialDir, title          *uint16
	flags                      uint32
	fileOffset, fileExtension  uint16
	defExt                     *uint16
	custData, hook             uintptr
	templateName               *uint16
	reserved                   uintptr
	dwReserved, flagsEx        uint32
}

func pickFiles(owner uintptr) []string {
	buf := make([]uint16, 65536)
	filter := utf16.Encode([]rune("Videos\x00*.mp4;*.mkv;*.mov;*.avi;*.webm;*.flv;*.wmv;*.m4v;*.ts\x00Todos\x00*.*\x00\x00"))
	o := openFileName{owner: owner, filter: &filter[0], file: &buf[0], maxFile: uint32(len(buf)),
		// explorer, multiselect, file must exist, keep working dir
		flags: 0x00080000 | 0x00000200 | 0x00001000 | 0x00000008}
	o.size = uint32(unsafe.Sizeof(o))
	if r, _, _ := getOpen.Call(uintptr(unsafe.Pointer(&o))); r == 0 {
		return nil
	}
	var parts []string
	start := 0
	for i := 0; i < len(buf); i++ {
		if buf[i] == 0 {
			if i == start {
				break
			}
			parts = append(parts, string(utf16.Decode(buf[start:i])))
			start = i + 1
		}
	}
	if len(parts) < 2 {
		return parts
	}
	var res []string
	for _, n := range parts[1:] {
		res = append(res, filepath.Join(parts[0], n))
	}
	return res
}

func installFFmpeg(dir string) error {
	ffmpegPath = filepath.Join(dir, "ffmpeg-9.0.2.exe")
	zr, err := gzip.NewReader(bytes.NewReader(ffmpegGz))
	if err != nil {
		return err
	}
	// gzip trailer holds the uncompressed size
	n := ffmpegGz[len(ffmpegGz)-4:]
	want := int64(n[0]) | int64(n[1])<<8 | int64(n[2])<<16 | int64(n[3])<<24
	if st, err := os.Stat(ffmpegPath); err == nil && st.Size() == want {
		return nil
	}
	f, err := os.CreateTemp(dir, "ffmpeg-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = io.Copy(f, zr)
	f.Close()
	if err != nil {
		return err
	}
	os.Remove(ffmpegPath)
	return os.Rename(f.Name(), ffmpegPath)
}

func main() {
	cache, err := os.UserCacheDir()
	if err != nil {
		alert(err.Error())
		return
	}
	dir := filepath.Join(cache, "Compacta")
	os.MkdirAll(dir, 0o755)
	w := webview2.NewWithOptions(webview2.WebViewOptions{AutoFocus: true, DataPath: dir,
		WindowOptions: webview2.WindowOptions{Title: "Compacta — compresor de video", Width: 1100, Height: 760, Center: true}})
	if w == nil {
		alert("Falta Microsoft Edge WebView2 Runtime.\nInstálalo desde la página oficial de Microsoft y vuelve a abrir Compacta.")
		return
	}
	defer w.Destroy()

	var mu sync.Mutex
	var cancel context.CancelFunc
	var done sync.WaitGroup
	allowed := map[string]Info{}
	var lastOut string

	send := func(fn string, v any) {
		b, _ := json.Marshal(v)
		w.Dispatch(func() { w.Eval(fn + "(" + string(b) + ")") })
	}
	add := func(paths []string) {
		for _, p := range paths {
			in, err := probe(p)
			if err != nil {
				send("onError", err.Error())
				continue
			}
			mu.Lock()
			allowed[p] = in
			mu.Unlock()
			send("onFile", in)
		}
	}
	var setup sync.Once
	var setupErr error
	ensure := func() error {
		setup.Do(func() { setupErr = installFFmpeg(dir) })
		return setupErr
	}

	w.Bind("uiReady", func() {
		go func() {
			if err := ensure(); err != nil {
				send("onError", "No se pudo preparar el motor: "+err.Error())
				return
			}
			send("onReady", true)
			var args []string
			for _, a := range os.Args[1:] { // videos dropped on the .exe icon
				if p, err := filepath.Abs(a); err == nil && !strings.HasPrefix(a, "-") {
					args = append(args, p)
				}
			}
			add(args)
		}()
	})
	w.Bind("pick", func() {
		// open the dialog outside the WebView2 message callback
		w.Dispatch(func() {
			files := pickFiles(uintptr(w.Window()))
			go add(files)
		})
	})
	w.Bind("start", func(path string, o Opts) {
		mu.Lock()
		in, ok := allowed[path]
		if !ok || cancel != nil {
			mu.Unlock()
			return
		}
		ctx, c := context.WithCancel(context.Background())
		cancel = c
		done.Add(1)
		mu.Unlock()
		go func() {
			defer done.Done()
			res, err := compress(ctx, in, o, func(p, s float64, engine string) {
				send("onProgress", map[string]any{"pct": p, "speed": s, "engine": engine, "dur": in.Dur})
			})
			c()
			mu.Lock()
			cancel = nil
			if res.Out != "" {
				lastOut = res.Out
			}
			mu.Unlock()
			m := map[string]any{"path": path, "res": res}
			if err != nil {
				m["error"] = err.Error()
			}
			send("onDone", m)
		}()
	})
	w.Bind("stop", func() {
		mu.Lock()
		defer mu.Unlock()
		if cancel != nil {
			cancel()
		}
	})
	w.Bind("reveal", func() {
		mu.Lock()
		defer mu.Unlock()
		if lastOut != "" {
			c := exec.Command("explorer.exe")
			c.SysProcAttr = &syscall.SysProcAttr{CmdLine: `explorer.exe /select,"` + lastOut + `"`}
			c.Start()
		}
	})

	w.SetHtml(strings.Replace(uiHTML, "/*THREE*/", threeJS, 1))
	w.Run()

	mu.Lock()
	if cancel != nil {
		cancel()
	}
	mu.Unlock()
	done.Wait()
}
