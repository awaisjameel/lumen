// Package ai runs Lumen's models with ONNX Runtime: SigLIP 2 for search and
// Things, YuNet and SFace for faces (OCR later). It knows nothing about the
// database; the index package feeds it pixels and text and stores what
// comes back.
//
// ONNX Runtime 1.24.4 (the last DirectML build) and DirectML ship beside the
// executable (deps/runtime in development). The image and face models run
// on the GPU through DirectML when one is usable, and on the CPU otherwise;
// the small text model always runs on the CPU, where one query is quickest.
package ai

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"runtime/trace"
	"sync"
	"sync/atomic"
	"time"

	ort "github.com/yalue/onnxruntime_go"

	"lumen/internal/core"
)

var (
	initMu  sync.Mutex
	initDir string
	errInit error // Init's result, returned again by later calls

	// errDirectML is why the DirectML shipped with Lumen could not be loaded.
	// The GPU is then refused: ONNX Runtime would otherwise find the older
	// DirectML.dll in System32, which Lumen's models are never tested on.
	errDirectML error
)

// Init loads ONNX Runtime from dir. Later calls return the first result.
func Init(dir string) error {
	initMu.Lock()
	defer initMu.Unlock()
	if initDir != "" {
		return errInit
	}
	initDir = dir
	loadDirectML(dir)
	ort.SetSharedLibraryPath(filepath.Join(dir, "onnxruntime.dll"))
	if err := ort.InitializeEnvironment(ort.WithLogLevelError()); err != nil {
		errInit = fmt.Errorf("start ONNX Runtime: %w", err)
		return errInit
	}
	slog.Info("ONNX Runtime ready", "version", ort.GetVersion())
	return nil
}

// loadDirectML loads the DirectML in dir. Without it only the CPU is
// available, which still works.
func loadDirectML(dir string) {
	if errDirectML = preloadDirectML(dir); errDirectML != nil {
		slog.Warn("DirectML unavailable; models will run on the CPU", "err", errDirectML)
	}
}

// Shutdown releases ONNX Runtime. Every session must be closed first.
func Shutdown() {
	initMu.Lock()
	defer initMu.Unlock()
	if initDir != "" && errInit == nil {
		if err := ort.DestroyEnvironment(); err != nil {
			slog.Warn("stop ONNX Runtime", "err", err)
		}
	}
}

// Device is where a model runs.
type Device = core.Device

// The devices.
const (
	GPU = core.DeviceGPU
	CPU = core.DeviceCPU
)

// session is one loaded model: one input, float32 outputs.
type session struct {
	s       *ort.DynamicAdvancedSession
	device  Device
	outputs []string
}

// openSession loads a model on the given device. threads limits CPU threads
// (0 = ONNX Runtime's choice). outputs names the outputs run returns; with
// none it returns the model's embedding (pooler_output when the model has
// one, else its first output).
func openSession(path string, device Device, threads int, outputs ...string) (*session, error) {
	return openSessionWithInput(path, device, threads, "", outputs...)
}

// A prepared model can supply its input and output names to avoid a separate
// session just to discover them. An empty input keeps the discovery path.
func openSessionWithInput(path string, device Device, threads int, input string, outputs ...string) (*session, error) {
	defer trace.StartRegion(context.Background(), "ai.session_open").End()
	if device == GPU && errDirectML != nil {
		return nil, fmt.Errorf("DirectML: %w", errDirectML)
	}
	opts, err := ort.NewSessionOptions()
	if err != nil {
		return nil, err
	}
	defer destroy(opts)
	for _, kv := range [][2]string{
		// Idle worker threads otherwise busy-wait after every run, starving
		// libvips and other sessions (10 to 25 times slower in Phase 0).
		{"session.intra_op.allow_spinning", "0"},
		{"session.inter_op.allow_spinning", "0"},
	} {
		if err := opts.AddSessionConfigEntry(kv[0], kv[1]); err != nil {
			return nil, err
		}
	}
	// The full optimisation level mis-fuses the fp16 layer norms in these
	// exports (ONNX Runtime 1.24); extended keeps every useful fusion.
	if err := opts.SetGraphOptimizationLevel(ort.GraphOptimizationLevelEnableExtended); err != nil {
		return nil, err
	}
	if threads > 0 {
		if err := opts.SetIntraOpNumThreads(threads); err != nil {
			return nil, err
		}
	}
	if device == GPU {
		// DirectML requires both of these.
		if err := opts.SetMemPattern(false); err != nil {
			return nil, err
		}
		if err := opts.SetExecutionMode(ort.ExecutionModeSequential); err != nil {
			return nil, err
		}
		if err := opts.AppendExecutionProviderDirectML(0); err != nil {
			return nil, fmt.Errorf("DirectML: %w", err)
		}
	}
	if input == "" {
		in, out, err := modelIO(path)
		if err != nil {
			return nil, err
		}
		input = in
		if len(outputs) == 0 {
			// A raw export also has hidden states. It is the pooled embedding we need.
			outputs = []string{out[0]}
			for _, o := range out {
				if o == "pooler_output" {
					outputs[0] = o
				}
			}
		}
	}
	s, err := ort.NewDynamicAdvancedSession(path, []string{input}, outputs, opts)
	if err != nil {
		return nil, fmt.Errorf("load model %s: %w", filepath.Base(path), err)
	}
	return &session{s: s, device: device, outputs: outputs}, nil
}

// modelNames caches modelIO's answers by model path.
var modelNames sync.Map // path -> ioNames

type ioNames struct {
	in  string
	out []string
}

// modelIO returns the name of a model's one input and of its outputs.
// ONNX Runtime can only tell by loading the model, so each model file is
// asked once, on the CPU without optimising (the names depend on neither),
// not on every reload after it was freed for being idle.
func modelIO(path string) (in string, out []string, err error) {
	if v, ok := modelNames.Load(path); ok {
		n := v.(ioNames) // only ioNames are stored
		return n.in, n.out, nil
	}
	defer trace.StartRegion(context.Background(), "ai.model_discovery").End()
	// Unoptimised: the quickest session to build, and the full optimisation
	// level can't build these models at all (see openSession).
	opts, err := ort.NewSessionOptions()
	if err != nil {
		return "", nil, err
	}
	defer destroy(opts)
	if err := opts.SetGraphOptimizationLevel(ort.GraphOptimizationLevelDisableAll); err != nil {
		return "", nil, err
	}
	ins, outs, err := ort.GetInputOutputInfoWithOptions(path, opts)
	if err != nil {
		return "", nil, fmt.Errorf("read model %s: %w", filepath.Base(path), err)
	}
	if len(ins) != 1 || len(outs) == 0 {
		return "", nil, fmt.Errorf("model %s: want one input and an output, got %d and %d", filepath.Base(path), len(ins), len(outs))
	}
	n := ioNames{in: ins[0].Name}
	for _, o := range outs {
		n.out = append(n.out, o.Name)
	}
	modelNames.Store(path, n)
	return n.in, n.out, nil
}

// errClosed means the model was freed (or failed to reload after a GPU error).
var errClosed = errors.New("model is not loaded")

// gpu lets one model at a time run on the GPU: DirectML can't run one
// session from several threads, and models taking turns share it without
// fighting over its memory and queue. The image model comes first: it has
// only the GPU to run on quickly, where the face models run nearly as well on
// the CPU. So they take the GPU only when it is free and the image model
// isn't waiting for it (tryRun), and run on the CPU otherwise; the image
// model then waits for one face run at most, a few milliseconds.
var gpu gpuGate

// gpuRest is how long the GPU is left alone after each run, as a share of the
// run, so the models keep it busy at most two thirds of the time. A laptop's
// GPU is usually part of its processor and also draws the screen and every
// program's windows: kept busy run after run by the models, it made them
// stutter.
const gpuRest = 0.5

// gpuGate is the GPU's turns and rests.
type gpuGate struct {
	mu      sync.Mutex
	waiting atomic.Int32 // run calls waiting for mu
	rested  time.Time    // when the GPU may run again; guarded by mu
}

// run waits for the GPU's turn and rest, then calls fn on it.
func (g *gpuGate) run(fn func()) {
	wait := trace.StartRegion(context.Background(), "ai.gpu_wait")
	g.waiting.Add(1)
	g.mu.Lock()
	g.waiting.Add(-1)
	defer g.mu.Unlock()
	time.Sleep(time.Until(g.rested))
	wait.End()
	g.timed(fn)
}

// try calls fn on the GPU if it is free, rested and no run is waiting for
// it, reporting whether it did.
func (g *gpuGate) try(fn func()) bool {
	if g.waiting.Load() > 0 || !g.mu.TryLock() {
		return false
	}
	defer g.mu.Unlock()
	if time.Now().Before(g.rested) {
		return false
	}
	g.timed(fn)
	return true
}

// timed calls fn and sets the rest after it. Call with mu held.
func (g *gpuGate) timed(fn func()) {
	start := time.Now()
	fn()
	g.rested = time.Now().Add(time.Duration(gpuRest * float64(time.Since(start))))
}

// run feeds one input and returns each output's data (copied), in the order
// openSession named them, waiting for the GPU if it runs there. Safe for
// concurrent use.
func (s *session) run(in ort.Value) (out [][]float32, err error) {
	if s != nil && s.device == GPU {
		gpu.run(func() { out, err = s.exec(in) })
		return out, err
	}
	return s.exec(in)
}

// tryRun is run on the GPU if it is free, rested and no run is waiting for
// it, reporting whether it ran.
func (s *session) tryRun(in ort.Value) (out [][]float32, ran bool, err error) {
	ran = gpu.try(func() { out, err = s.exec(in) })
	return out, ran, err
}

func (s *session) exec(in ort.Value) ([][]float32, error) {
	defer trace.StartRegion(context.Background(), "ai.inference").End()
	if s == nil || s.s == nil {
		return nil, errClosed
	}
	outs := make([]ort.Value, len(s.outputs)) // ONNX Runtime allocates them
	if err := s.s.Run([]ort.Value{in}, outs); err != nil {
		for _, o := range outs { // a run can fail after making some of them
			if o != nil {
				destroy(o)
			}
		}
		return nil, err
	}
	data := make([][]float32, len(outs))
	var err error
	for i, o := range outs {
		if t, ok := o.(*ort.Tensor[float32]); ok {
			data[i] = append([]float32(nil), t.GetData()...)
		} else if err == nil {
			err = fmt.Errorf("model output %s is not float32", s.outputs[i])
		}
		destroy(o)
	}
	return data, err
}

func (s *session) close() {
	if s != nil && s.s != nil {
		destroy(s.s)
		s.s = nil
	}
}

// destroy frees an ONNX Runtime object. Freeing can't usefully fail, and
// there is nothing to do if it does, so the error is dropped here, once.
func destroy(v interface{ Destroy() error }) { _ = v.Destroy() }
