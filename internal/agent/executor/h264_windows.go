//go:build windows && (amd64 || arm64)

package executor

// The inbox, synchronous Media Foundation H.264 transform. Keep all its COM
// objects on one locked thread. No system-wide codec installation or subprocess.
import (
	"fmt"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	mfPlatform = windows.NewLazySystemDLL("mfplat.dll")
	mfH264     = windows.NewLazySystemDLL("mfh264enc.dll")
	mfStartup  = mfPlatform.NewProc("MFStartup")
	mfShutdown = mfPlatform.NewProc("MFShutdown")
	mfType     = mfPlatform.NewProc("MFCreateMediaType")
	mfSample   = mfPlatform.NewProc("MFCreateSample")
	mfBuffer   = mfPlatform.NewProc("MFCreateMemoryBuffer")
	coCreate   = windows.NewLazySystemDLL("ole32.dll").NewProc("CoCreateInstance")
)

func videoAvailable() bool {
	for _, p := range []*windows.LazyProc{mfStartup, mfShutdown, mfType, mfSample, mfBuffer, coCreate} {
		if p.Find() != nil {
			return false
		}
	}
	return mfH264.Load() == nil
}

func mfGUID(id string) *windows.GUID {
	g, err := windows.GUIDFromString("{" + id + "}")
	if err != nil {
		panic(err) // SDK constants only
	}
	return &g
}

type mfObject struct{ vtable *[46]uintptr }

// Vtable slots from mftransform.h, mfobjects.h and icodecapi.h (including
// IUnknown). 64-bit only: UINT64 and LONGLONG consume one argument slot.
const (
	mftOutputInfo   = 7
	mftSetInput     = 15
	mftSetOutput    = 16
	mftMessage      = 23
	mftInput        = 24
	mftOutput       = 25
	attrSet32       = 21
	attrSet64       = 22
	attrSetGUID     = 24
	sampleTime      = 36
	sampleDuration  = 38
	sampleAddBuffer = 42
	bufferLock      = 3
	bufferUnlock    = 4
	bufferSetLength = 6
	codecSetValue   = 9
)

func mfResult(op string, hr uintptr) error {
	if int32(hr) < 0 {
		return fmt.Errorf("%s: HRESULT 0x%08x", op, uint32(hr))
	}
	return nil
}

//go:uintptrescapes
func (o *mfObject) call(method int, args ...uintptr) uintptr {
	r, _, _ := syscall.SyscallN(o.vtable[method], append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)...)
	return r
}

func (o *mfObject) release() {
	if o != nil {
		o.call(2)
	}
}

type h264Encoder struct {
	mft              *mfObject
	output, buffer   *mfObject
	w, h, fps, index int
}

func (e *h264Encoder) close() {
	e.buffer.release()
	e.output.release()
	e.mft.release()
	mfShutdown.Call()
	windows.CoUninitialize()
}

func newH264Encoder(w, h, fps int) (*h264Encoder, error) {
	if err := windows.CoInitializeEx(0, windows.COINIT_MULTITHREADED); err != nil && err != syscall.Errno(1) { // S_FALSE
		return nil, err
	}
	hr, _, _ := mfStartup.Call(0x20070, 1) // MF_VERSION, MFSTARTUP_LITE
	if err := mfResult("MFStartup", hr); err != nil {
		windows.CoUninitialize()
		return nil, err
	}
	e := &h264Encoder{w: w, h: h, fps: fps}
	if err := e.init(); err != nil {
		e.close()
		return nil, err
	}
	return e, nil
}

func (e *h264Encoder) init() error {
	clsid := mfGUID("6ca50344-051a-4ded-9779-a43305165e35") // CMSH264EncoderMFT
	iid := mfGUID("bf94c121-5b05-4e6f-8000-ba598961414d")   // IMFTransform
	hr, _, _ := coCreate.Call(uintptr(unsafe.Pointer(clsid)), 0, 1, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&e.mft)))
	if err := mfResult("H.264 encoder", hr); err != nil {
		return err
	}
	var codec *mfObject
	if int32(e.mft.call(0, uintptr(unsafe.Pointer(mfGUID("901db4c7-31ce-41a2-85dc-8fa0bf41b8da"))), uintptr(unsafe.Pointer(&codec)))) >= 0 {
		defer codec.release()
		// Some Windows versions only expose a subset of ICodecAPI options.
		set := func(id string, typ, value uint64) {
			v := [3]uint64{typ, value, 0} // VARIANT (VT_BOOL or VT_UI4)
			codec.call(codecSetValue, uintptr(unsafe.Pointer(mfGUID(id))), uintptr(unsafe.Pointer(&v)))
		}
		set("9c27891a-ed7a-40e1-88e8-b22727a024ee", 11, 0xffff)        // low latency
		set("143a0ff6-a131-43da-b81e-98fbb8ec378e", 11, 0xffff)        // real time
		set("98332df8-03cd-476b-89fa-3f9e442dec9f", 19, 0)             // prefer speed
		set("95f31b26-95a4-41aa-9303-246a7fc6eef1", 19, uint64(e.fps)) // GOP
		set("8d390aac-dc5c-4200-b57f-814d04babab2", 19, 0)             // no B frames
	}
	// Microsoft requires the compressed output type before the NV12 input.
	if err := e.setType(true); err != nil {
		return err
	}
	if err := e.setType(false); err != nil {
		return err
	}
	var info struct{ flags, size, alignment uint32 }
	if err := mfResult("GetOutputStreamInfo", e.mft.call(mftOutputInfo, 0, uintptr(unsafe.Pointer(&info)))); err != nil {
		return err
	}
	if info.flags&0x100 != 0 || info.size == 0 || info.size > 16<<20 {
		return fmt.Errorf("unsupported H.264 output buffer: %+v", info)
	}
	var err error
	e.output, e.buffer, err = newSample(int(info.size))
	if err != nil {
		return err
	}
	for _, msg := range []uintptr{0x10000000, 0x10000003} { // begin streaming, start of stream
		if err := mfResult("ProcessMessage", e.mft.call(mftMessage, msg, 0)); err != nil {
			return err
		}
	}
	return nil
}

func (e *h264Encoder) setType(output bool) error {
	var mt *mfObject
	hr, _, _ := mfType.Call(uintptr(unsafe.Pointer(&mt)))
	if err := mfResult("MFCreateMediaType", hr); err != nil {
		return err
	}
	defer mt.release()
	method, subtype := mftSetInput, "3231564e" // NV12
	if output {
		method, subtype = mftSetOutput, "34363248" // H264
	}
	for _, pair := range [][2]string{
		{"48eba18e-f8c9-4687-bf11-0a74c9f96a8f", "73646976"}, // major: video
		{"f7e34c9a-42e8-4714-b74b-cb29d72c35e5", subtype},
	} {
		v := mfGUID(pair[1] + "-0000-0010-8000-00aa00389b71")
		if err := mfResult("SetGUID", mt.call(attrSetGUID, uintptr(unsafe.Pointer(mfGUID(pair[0]))), uintptr(unsafe.Pointer(v)))); err != nil {
			return err
		}
	}
	for _, a := range []struct {
		key        string
		slot       int
		value      int
		compressed bool
	}{
		{"1652c33d-d6b2-4012-b834-72030849a37d", attrSet64, e.w<<32 | e.h, false},            // frame size
		{"c459a2e8-3d2c-4e44-b132-fee5156c7bb0", attrSet64, e.fps<<32 | 1, false},            // frame rate
		{"c6376a1e-8d0a-4027-be45-6d9a0ad39bb6", attrSet64, 1<<32 | 1, false},                // square pixels
		{"e2724bb8-e676-4806-b4b2-a8d6efb44ccd", attrSet32, 2, false},                        // progressive
		{"20332624-fb0d-4d9e-bd0d-cbf6786c102e", attrSet32, max(1_000_000, e.w*e.h*4), true}, // bps
		{"ad76a80b-2d5c-4e0b-b375-64e520137036", attrSet32, 66, true},                        // baseline
	} {
		if !output && a.compressed {
			continue
		}
		if err := mfResult("SetAttribute", mt.call(a.slot, uintptr(unsafe.Pointer(mfGUID(a.key))), uintptr(a.value))); err != nil {
			return err
		}
	}
	return mfResult("SetMediaType", e.mft.call(method, 0, uintptr(unsafe.Pointer(mt)), 0))
}

func newSample(size int) (*mfObject, *mfObject, error) {
	var sample, buf *mfObject
	hr, _, _ := mfSample.Call(uintptr(unsafe.Pointer(&sample)))
	if err := mfResult("MFCreateSample", hr); err != nil {
		return nil, nil, err
	}
	hr, _, _ = mfBuffer.Call(uintptr(size), uintptr(unsafe.Pointer(&buf)))
	if err := mfResult("MFCreateMemoryBuffer", hr); err != nil {
		sample.release()
		return nil, nil, err
	}
	if err := mfResult("AddBuffer", sample.call(sampleAddBuffer, uintptr(unsafe.Pointer(buf)))); err != nil {
		buf.release()
		sample.release()
		return nil, nil, err
	}
	return sample, buf, nil
}

func (o *mfObject) lock() ([]byte, int, error) {
	var data *byte
	var capacity, n uint32
	hr := o.call(bufferLock, uintptr(unsafe.Pointer(&data)), uintptr(unsafe.Pointer(&capacity)), uintptr(unsafe.Pointer(&n)))
	if err := mfResult("Lock", hr); err != nil {
		return nil, 0, err
	}
	return unsafe.Slice(data, capacity), int(n), nil
}

func (e *h264Encoder) encode(bgra []byte) ([]byte, error) {
	// ProcessInput may retain its sample. Never overwrite it on the next tick.
	size := e.w * e.h * 3 / 2
	sample, buf, err := newSample(size)
	if err != nil {
		return nil, err
	}
	defer sample.release()
	defer buf.release()
	pixels, _, err := buf.lock()
	if err != nil {
		return nil, err
	}
	bgraToNV12(pixels, bgra, e.w, e.h)
	buf.call(bufferUnlock)
	buf.call(bufferSetLength, uintptr(size))
	sample.call(sampleTime, uintptr(e.index*10_000_000/e.fps))
	sample.call(sampleDuration, uintptr(10_000_000/e.fps))
	e.index++
	if err := mfResult("ProcessInput", e.mft.call(mftInput, 0, uintptr(unsafe.Pointer(sample)), 0)); err != nil {
		return nil, err
	}
	e.buffer.call(bufferSetLength, 0)
	out := struct {
		stream uint32
		sample *mfObject
		status uint32
		events *mfObject
	}{sample: e.output}
	var status uint32
	hr := e.mft.call(mftOutput, 0, 1, uintptr(unsafe.Pointer(&out)), uintptr(unsafe.Pointer(&status)))
	out.events.release()
	if uint32(hr) == 0xc00d6d72 { // MF_E_TRANSFORM_NEED_MORE_INPUT
		return nil, nil
	}
	if err := mfResult("ProcessOutput", hr); err != nil {
		return nil, err
	}
	data, n, err := e.buffer.lock()
	if err != nil {
		return nil, err
	}
	defer e.buffer.call(bufferUnlock)
	return append([]byte(nil), data[:n]...), nil
}

// Studio range BT.601. Each 2x2 patch contributes four luma samples and one
// interleaved chroma pair. The top-down DIB and NV12 surface are both packed.
func bgraToNV12(dst, src []byte, w, h int) {
	uv := w * h
	for y := 0; y < h; y += 2 {
		for x := 0; x < w; x += 2 {
			i := y*w + x
			var r, g, b int
			for _, j := range [4]int{i, i + 1, i + w, i + w + 1} {
				p := src[4*j : 4*j+3]
				pr, pg, pb := int(p[2]), int(p[1]), int(p[0])
				dst[j] = byte(16 + ((66*pr + 129*pg + 25*pb + 128) >> 8))
				r, g, b = r+pr, g+pg, b+pb
			}
			dst[uv] = byte(128 + ((-38*r - 74*g + 112*b + 512) >> 10))
			dst[uv+1] = byte(128 + ((112*r - 94*g - 18*b + 512) >> 10))
			uv += 2
		}
	}
}
