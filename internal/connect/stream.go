package connect

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	pcmSampleRate     = 44100
	pcmChannels       = 2
	pcmBytesPerSample = 2
	frameDuration     = 20 * time.Millisecond
	pcmFrameBytes     = (pcmSampleRate * pcmChannels * pcmBytesPerSample) / 50 // 3528 bytes per 20ms
	pcmChannelCap     = 5                                                      // 100ms backpressure buffer
	burstBufferMax    = 16384                                                  // ~400ms pre-roll at 320kbps
	subscriberChanCap = 64
)

// EncoderStarter launches an audio encoder reading 44.1kHz 16-bit LE stereo PCM from stdin
// and writing encoded MP3 bytes to stdout.
type EncoderStarter func(ctx context.Context, encoderPath string) (stdin io.WriteCloser, stdout io.ReadCloser, wait func() error, err error)

// StreamHub reads raw PCM frames from a FIFO written by go-librespot, paces them at 1.0x
// real time (emitting silence when idle), encodes to 320kbps CBR MP3 via lame, and fans out
// the live HTTP audio stream to connected Sonos speakers.
type StreamHub struct {
	fifoPath       string
	encoderPath    string
	logger         *slog.Logger
	EncoderStarter EncoderStarter

	pcmCh        chan []byte
	silenceFrame []byte

	mu          sync.Mutex
	started     bool
	closed      bool
	cancel      context.CancelFunc
	hubCtx      context.Context
	fifoFile    *os.File
	subscribers map[chan []byte]struct{}
	burstBuf    []byte

	listeners atomic.Int32
	wg        sync.WaitGroup
}

// NewStreamHub creates a StreamHub configured for the given FIFO path and lame binary path.
func NewStreamHub(fifoPath, encoderPath string, logger *slog.Logger) *StreamHub {
	if logger == nil {
		logger = slog.Default()
	}
	if encoderPath == "" {
		encoderPath = "lame"
	}
	return &StreamHub{
		fifoPath:     fifoPath,
		encoderPath:  encoderPath,
		logger:       logger,
		pcmCh:        make(chan []byte, pcmChannelCap),
		silenceFrame: make([]byte, pcmFrameBytes),
		subscribers:  make(map[chan []byte]struct{}),
	}
}

// Start creates the FIFO, opens it for reading/writing, and begins pacing and encoding audio.
func (h *StreamHub) Start(ctx context.Context) error {
	h.mu.Lock()
	if h.started {
		h.mu.Unlock()
		return nil
	}
	if h.closed {
		h.mu.Unlock()
		return errors.New("stream hub is closed")
	}

	if err := os.MkdirAll(filepath.Dir(h.fifoPath), 0o700); err != nil {
		h.mu.Unlock()
		return fmt.Errorf("create fifo parent dir: %w", err)
	}
	_ = os.Remove(h.fifoPath)
	if err := syscall.Mkfifo(h.fifoPath, 0o600); err != nil {
		h.mu.Unlock()
		return fmt.Errorf("create audio fifo: %w", err)
	}

	// Open O_RDWR so a reader is always present for go-librespot's O_WRONLY|O_NONBLOCK open
	// and closing the writer never sends EOF to our reader loop.
	fifoFile, err := os.OpenFile(h.fifoPath, os.O_RDWR, 0)
	if err != nil {
		_ = os.Remove(h.fifoPath)
		h.mu.Unlock()
		return fmt.Errorf("open audio fifo: %w", err)
	}

	if ctx == nil {
		ctx = context.Background()
	}
	hubCtx, cancel := context.WithCancel(ctx)
	h.fifoFile = fifoFile
	h.hubCtx = hubCtx
	h.cancel = cancel
	h.started = true
	h.mu.Unlock()

	h.wg.Add(2)
	go h.readFIFOLoop(hubCtx, fifoFile)
	go h.encoderSupervisor(hubCtx)
	return nil
}

// FlushPCM drains any buffered raw PCM frames so skips/seeks/plays take effect promptly.
func (h *StreamHub) FlushPCM() {
	for {
		select {
		case <-h.pcmCh:
		default:
			return
		}
	}
}

// ActiveListeners returns the number of currently connected HTTP stream subscribers.
func (h *StreamHub) ActiveListeners() int {
	return int(h.listeners.Load())
}

// ServeStream serves the live 320kbps MP3 audio stream over HTTP.
func (h *StreamHub) ServeStream(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "audio/mpeg")
	w.Header().Set("Cache-Control", "no-store, no-cache")
	w.Header().Set("icy-name", "Home Automation Spotify")
	w.Header().Set("icy-br", "320")

	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}

	h.mu.Lock()
	if !h.started || h.closed || h.hubCtx == nil {
		h.mu.Unlock()
		http.Error(w, "spotify stream is unavailable", http.StatusServiceUnavailable)
		return
	}
	hubCtx := h.hubCtx
	subCh := make(chan []byte, subscriberChanCap)
	h.subscribers[subCh] = struct{}{}
	var initialBurst []byte
	if len(h.burstBuf) > 0 {
		initialBurst = make([]byte, len(h.burstBuf))
		copy(initialBurst, h.burstBuf)
	}
	h.mu.Unlock()

	h.listeners.Add(1)
	defer func() {
		h.listeners.Add(-1)
		h.mu.Lock()
		delete(h.subscribers, subCh)
		h.mu.Unlock()
	}()

	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})

	w.WriteHeader(http.StatusOK)
	if len(initialBurst) > 0 {
		if _, err := w.Write(initialBurst); err != nil {
			return
		}
		_ = rc.Flush()
	}

	for {
		select {
		case <-r.Context().Done():
			return
		case <-hubCtx.Done():
			return
		case chunk := <-subCh:
			if len(chunk) == 0 {
				continue
			}
			if _, err := w.Write(chunk); err != nil {
				return
			}
			_ = rc.Flush()
		}
	}
}

// Close shuts down the FIFO reader, encoder supervisor, and active stream subscribers.
func (h *StreamHub) Close() error {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil
	}
	h.closed = true
	cancel := h.cancel
	fifoFile := h.fifoFile
	h.fifoFile = nil
	h.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if fifoFile != nil {
		_ = fifoFile.SetReadDeadline(time.Now())
		_ = fifoFile.Close()
	}
	_ = os.Remove(h.fifoPath)

	h.wg.Wait()
	return nil
}

func (h *StreamHub) readFIFOLoop(ctx context.Context, fifoFile *os.File) {
	defer h.wg.Done()

	buf := make([]byte, pcmFrameBytes)
	for {
		if ctx.Err() != nil {
			return
		}
		_, err := io.ReadFull(fifoFile, buf)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, os.ErrClosed) || errors.Is(err, io.EOF) {
				return
			}
			if os.IsTimeout(err) {
				continue
			}
			h.logger.Warn("audio fifo read error", "error", err)
			return
		}

		frame := make([]byte, pcmFrameBytes)
		copy(frame, buf)
		select {
		case h.pcmCh <- frame:
		case <-ctx.Done():
			return
		}
	}
}

func (h *StreamHub) encoderSupervisor(ctx context.Context) {
	defer h.wg.Done()

	starter := h.EncoderStarter
	if starter == nil {
		starter = defaultEncoderStarter
	}

	for {
		if ctx.Err() != nil {
			return
		}

		encCtx, encCancel := context.WithCancel(ctx)
		stdin, stdout, waitFn, err := starter(encCtx, h.encoderPath)
		if err != nil {
			encCancel()
			if ctx.Err() != nil {
				return
			}
			h.logger.Warn("failed starting mp3 encoder", "error", err)
			if !sleepContext(ctx, time.Second) {
				return
			}
			continue
		}

		var pacerWG sync.WaitGroup
		pacerWG.Add(1)
		go func() {
			defer pacerWG.Done()
			defer stdin.Close()
			h.pacePCMToEncoder(encCtx, stdin)
		}()

		readBuf := make([]byte, 4096)
		for {
			n, readErr := stdout.Read(readBuf)
			if n > 0 {
				chunk := make([]byte, n)
				copy(chunk, readBuf[:n])
				h.broadcastMP3(chunk)
			}
			if readErr != nil {
				break
			}
		}

		encCancel()
		pacerWG.Wait()
		_ = stdout.Close()
		if waitFn != nil {
			if err := waitFn(); err != nil && ctx.Err() == nil {
				h.logger.Warn("mp3 encoder exited", "error", err)
			}
		}

		if ctx.Err() != nil {
			return
		}
		if !sleepContext(ctx, 500*time.Millisecond) {
			return
		}
	}
}

func (h *StreamHub) pacePCMToEncoder(ctx context.Context, stdin io.WriteCloser) {
	ticker := time.NewTicker(frameDuration)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			var frame []byte
			select {
			case f := <-h.pcmCh:
				frame = f
			default:
				frame = h.silenceFrame
			}
			if _, err := stdin.Write(frame); err != nil {
				return
			}
		}
	}
}

func (h *StreamHub) broadcastMP3(chunk []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if len(chunk) >= burstBufferMax {
		h.burstBuf = append(h.burstBuf[:0], chunk[len(chunk)-burstBufferMax:]...)
	} else {
		h.burstBuf = append(h.burstBuf, chunk...)
		if len(h.burstBuf) > burstBufferMax {
			overflow := len(h.burstBuf) - burstBufferMax
			copy(h.burstBuf, h.burstBuf[overflow:])
			h.burstBuf = h.burstBuf[:burstBufferMax]
		}
	}

	for ch := range h.subscribers {
		select {
		case ch <- chunk:
		default:
			// Drop for slow consumers so the encoder pipeline never stalls.
		}
	}
}

func defaultEncoderStarter(ctx context.Context, encoderPath string) (io.WriteCloser, io.ReadCloser, func() error, error) {
	cmd := exec.CommandContext(
		ctx,
		encoderPath,
		"-r",
		"-s", "44.1",
		"--bitwidth", "16",
		"--signed",
		"--little-endian",
		"-m", "s",
		"-b", "320",
		"--cbr",
		"--flush",
		"--quiet",
		"-", "-",
	)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil, nil, fmt.Errorf("encoder stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, nil, nil, fmt.Errorf("encoder stdout pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, nil, nil, fmt.Errorf("start encoder %q: %w", encoderPath, err)
	}
	return stdin, stdout, cmd.Wait, nil
}

func sleepContext(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
