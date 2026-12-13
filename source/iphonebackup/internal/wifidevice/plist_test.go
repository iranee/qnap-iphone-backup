package wifidevice

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"math"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

func TestPlistRoundTrip(t *testing.T) {
	value := plist{
		"nested": plist{"escaped<&": "text<&\"\n", "empty": ""},
		"list":   []any{true, false, uint64(math.MaxUint64), int64(-3), 1.25, []byte{0, 1, 254}},
		"date":   time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC),
	}
	encoded, err := encodePlist(value)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(encoded, []byte(`<?xml version="1.0" encoding="UTF-8"?>`)) {
		t.Fatal("device-library XML detection prefix missing")
	}
	decoded, err := decodePlist(encoded)
	if err != nil || !reflect.DeepEqual(value, decoded) {
		t.Fatalf("round trip failed: %v", err)
	}
	second, err := encodePlist(value)
	if err != nil || !bytes.Equal(encoded, second) {
		t.Fatal("encoding is not deterministic")
	}
}

func TestRejectInvalidPlist(t *testing.T) {
	for name, body := range map[string]string{
		"duplicate":       "<key>x</key><string>a</string><key>x</key><string>b</string>",
		"no-value":        "<key>x</key>",
		"no-key":          "<string>x</string>",
		"nested-scalar":   "<key>x</key><string><true/></string>",
		"boolean-content": "<key>x</key><true>yes</true>",
		"bad-data":        "<key>x</key><data>?</data>",
		"bad-integer":     "<key>x</key><integer>18446744073709551616</integer>",
		"nonfinite":       "<key>x</key><real>NaN</real>",
		"unsupported":     "<key>x</key><uid>1</uid>",
		"deep":            "<key>x</key>" + strings.Repeat("<array>", 34) + strings.Repeat("</array>", 34),
		"nodes":           "<key>x</key><array>" + strings.Repeat("<true/>", 16385) + "</array>",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := decodePlist([]byte("<plist><dict>" + body + "</dict></plist>")); !errors.Is(err, errPlist) {
				t.Fatal("invalid document accepted")
			}
		})
	}
	for _, input := range []string{"", "bplist00", "<plist><array/></plist>", "<plist><dict/></plist><extra/>", "<plist xmlns='foreign'><dict/></plist>", strings.Repeat("x", maxMessageBytes+1)} {
		if _, err := decodePlist([]byte(input)); !errors.Is(err, errPlist) {
			t.Fatal("invalid root or size accepted")
		}
	}
}

func TestPlistEncoderLimits(t *testing.T) {
	for _, value := range []any{nil, struct{}{}, math.Inf(1), strings.Repeat("x", maxMessageBytes), make([]byte, maxMessageBytes)} {
		if _, err := encodePlist(plist{"value": value}); err == nil {
			t.Fatal("invalid or oversized value encoded")
		}
	}
}

type shortWriter struct{ bytes.Buffer }

func (w *shortWriter) Write(data []byte) (int, error) {
	if len(data) > 3 {
		data = data[:3]
	}
	return w.Buffer.Write(data)
}

type zeroWriter struct{}

func (zeroWriter) Write([]byte) (int, error) { return 0, nil }

func TestMessageFraming(t *testing.T) {
	var writer shortWriter
	value := plist{"Request": "GetValue"}
	if err := writeMessage(&writer, value); err != nil {
		t.Fatal(err)
	}
	decoded, err := readMessage(&writer)
	if err != nil || !reflect.DeepEqual(value, decoded) {
		t.Fatal("short writes broke frame")
	}
	if err := writeMessage(zeroWriter{}, value); !errors.Is(err, io.ErrShortWrite) {
		t.Fatal("zero write not rejected")
	}
	for _, size := range []uint32{0, maxMessageBytes + 1} {
		var header [4]byte
		binary.BigEndian.PutUint32(header[:], size)
		if _, err := readMessage(bytes.NewReader(header[:])); !errors.Is(err, errPlist) {
			t.Fatal("invalid frame length accepted")
		}
	}
	if _, err := readMessage(bytes.NewReader([]byte{0, 0, 0, 2, '<'})); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal("truncated body accepted")
	}
}

const binaryPlistGolden = "62706c6973743030d50102030405060708091355617363696954646174615464617465556974656d7357756e69636f64655474657874430001fe3341c85d2880000000a70a0b0c0d0e0f10090810ff13fffffffffffffffd140000000000000000ffffffffffffffff233ff4000000000000d11112566e6573746564526f6b644e2d6587d834dd1e0813191e232931363a434b4c4d4f586972757c7f0000000000000101000000000000001400000000000000000000000000000088"

func TestBinaryPlistGolden(t *testing.T) {
	// 向量由 Python 标准库 plistlib 独立生成，避免只验证自写编解码器互相兼容。
	data, err := hex.DecodeString(binaryPlistGolden)
	if err != nil {
		t.Fatal(err)
	}
	want := plist{
		"ascii": "text", "unicode": "中文\U0001D11E", "data": []byte{0, 1, 254},
		"items": []any{true, false, uint64(255), int64(-3), uint64(math.MaxUint64), 1.25, plist{"nested": "ok"}},
		"date":  time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC),
	}
	got, err := decodeBinaryPlist(data)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("independent binary vector mismatch: %v", err)
	}
	for length := 0; length < len(data); length++ {
		if _, err := decodeBinaryPlist(data[:length]); err == nil {
			t.Fatal("truncated vector accepted")
		}
	}
}

func binaryDocument(objects ...[]byte) []byte {
	data := []byte("bplist00")
	var offsets []byte
	for _, object := range objects {
		offsets = binary.BigEndian.AppendUint32(offsets, uint32(len(data)))
		data = append(data, object...)
	}
	table := len(data)
	data = append(data, offsets...)
	trailer := make([]byte, 32)
	trailer[6], trailer[7] = 4, 4
	binary.BigEndian.PutUint64(trailer[8:16], uint64(len(objects)))
	binary.BigEndian.PutUint64(trailer[24:32], uint64(table))
	return append(data, trailer...)
}

func binarySized(marker byte, count int, data []byte) []byte {
	if count < 15 {
		return append([]byte{marker | byte(count)}, data...)
	}
	header := binary.BigEndian.AppendUint32([]byte{marker | 15, 0x12}, uint32(count))
	return append(header, data...)
}

func binaryRecord(t *testing.T, value plist) []byte {
	t.Helper()
	var objects [][]byte
	var add func(any) uint32
	add = func(value any) uint32 {
		index := uint32(len(objects))
		objects = append(objects, nil)
		var object []byte
		switch v := value.(type) {
		case string:
			for _, b := range []byte(v) {
				if b > 127 {
					t.Fatal("binary test record requires ASCII strings")
				}
			}
			object = binarySized(0x50, len(v), []byte(v))
		case []byte:
			object = binarySized(0x40, len(v), v)
		case plist:
			keys := make([]string, 0, len(v))
			for key := range v {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			var refs []byte
			for _, key := range keys {
				refs = binary.BigEndian.AppendUint32(refs, add(key))
			}
			for _, key := range keys {
				refs = binary.BigEndian.AppendUint32(refs, add(v[key]))
			}
			object = binarySized(0xd0, len(keys), refs)
		default:
			t.Fatal("unsupported binary test value")
		}
		objects[index] = object
		return index
	}
	add(value)
	return binaryDocument(objects...)
}

func TestBinaryPlistRejectsInvalidObjects(t *testing.T) {
	ref := func(index uint32) []byte { return binary.BigEndian.AppendUint32(nil, index) }
	dict := []byte{0xd1, 0, 0, 0, 1, 0, 0, 0, 2}
	for name, data := range map[string][]byte{
		"empty":                   nil,
		"oversized":               make([]byte, maxMessageBytes+1),
		"wrong-root":              binaryDocument([]byte{0x09}),
		"self-cycle":              binaryDocument(append([]byte{0xd1}, append(ref(1), ref(0)...)...), []byte{0x51, 'k'}),
		"bad-reference":           binaryDocument(append([]byte{0xd1}, append(ref(1), ref(9)...)...), []byte{0x51, 'k'}),
		"duplicate-key":           binaryDocument([]byte{0xd2, 0, 0, 0, 1, 0, 0, 0, 1, 0, 0, 0, 2, 0, 0, 0, 2}, []byte{0x51, 'k'}, []byte{9}),
		"key-not-string":          binaryDocument(dict, []byte{9}, []byte{9}),
		"unsupported-uid":         binaryDocument(dict, []byte{0x51, 'k'}, []byte{0x80, 1}),
		"null":                    binaryDocument(dict, []byte{0x51, 'k'}, []byte{0}),
		"length-overflow":         binaryDocument(dict, []byte{0x51, 'k'}, []byte{0x4f, 0x13, 255, 255, 255, 255, 255, 255, 255, 255}),
		"truncated-length":        binaryDocument(dict, []byte{0x51, 'k'}, []byte{0x4f, 0x13, 1}),
		"length-not-integer":      binaryDocument(dict, []byte{0x51, 'k'}, []byte{0x4f, 0x50}),
		"read-into-next-object":   binaryDocument(dict, []byte{0x52, 'k'}, []byte{9}),
		"ASCII-high-byte":         binaryDocument(dict, []byte{0x51, 'k'}, []byte{0x51, 255}),
		"unpaired-high-surrogate": binaryDocument(dict, []byte{0x51, 'k'}, []byte{0x61, 0xd8, 0}),
		"unpaired-low-surrogate":  binaryDocument(dict, []byte{0x51, 'k'}, []byte{0x61, 0xdc, 0}),
		"invalid-real-width":      binaryDocument(dict, []byte{0x51, 'k'}, []byte{0x21, 0, 0}),
		"NaN":                     binaryDocument(dict, []byte{0x51, 'k'}, binary.BigEndian.AppendUint64([]byte{0x23}, math.Float64bits(math.NaN()))),
		"date-out-of-range":       binaryDocument(dict, []byte{0x51, 'k'}, binary.BigEndian.AppendUint64([]byte{0x33}, math.Float64bits(1e20))),
		"integer-overflow":        binaryDocument(dict, []byte{0x51, 'k'}, append([]byte{0x14, 1}, make([]byte, 15)...)),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := decodeBinaryPlist(data); !errors.Is(err, errPlist) {
				t.Fatal("invalid binary document accepted")
			}
		})
	}
	for _, mutate := range []func([]byte){
		func(data []byte) { data[len(data)-26] = 3 },
		func(data []byte) { data[len(data)-25] = 0 },
		func(data []byte) { binary.BigEndian.PutUint64(data[len(data)-24:], math.MaxUint64) },
		func(data []byte) { binary.BigEndian.PutUint64(data[len(data)-16:], 100) },
		func(data []byte) { binary.BigEndian.PutUint64(data[len(data)-8:], math.MaxUint64) },
		func(data []byte) { binary.BigEndian.PutUint32(data[len(data)-36:], 0) },
	} {
		data := binaryDocument([]byte{0xd0})
		mutate(data)
		if _, err := decodeBinaryPlist(data); !errors.Is(err, errPlist) {
			t.Fatal("invalid trailer or offset accepted")
		}
	}
}

func TestBinaryPlistExpansionLimits(t *testing.T) {
	for _, depth := range []int{16, 34} {
		objects := [][]byte{{0xd1, 0, 0, 0, 1, 0, 0, 0, 2}, {0x51, 'k'}}
		for i := 0; i < depth; i++ {
			next := uint32(len(objects) + 1)
			refs := binary.BigEndian.AppendUint32(nil, next)
			refs = binary.BigEndian.AppendUint32(refs, next)
			objects = append(objects, append([]byte{0xa2}, refs...))
		}
		objects = append(objects, []byte{9})
		if _, err := decodeBinaryPlist(binaryDocument(objects...)); !errors.Is(err, errPlist) {
			t.Fatal("depth or expansion limit not enforced")
		}
	}
	refs := make([]byte, 0, 256*4)
	for i := 0; i < 256; i++ {
		refs = binary.BigEndian.AppendUint32(refs, 3)
	}
	data := binaryDocument([]byte{0xd1, 0, 0, 0, 1, 0, 0, 0, 2}, []byte{0x51, 'k'}, binarySized(0xa0, 256, refs), binarySized(0x40, 8192, make([]byte, 8192)))
	if _, err := decodeBinaryPlist(data); !errors.Is(err, errPlist) {
		t.Fatal("shared data amplification accepted")
	}
}

func FuzzBinaryPlist(f *testing.F) {
	golden, _ := hex.DecodeString(binaryPlistGolden)
	f.Add(golden)
	f.Add(binaryDocument([]byte{0xd0}))
	f.Add(binaryDocument([]byte{0xd1, 0, 0, 0, 1, 0, 0, 0, 2}, []byte{0x51, 'k'}, []byte{9}))
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > maxMessageBytes {
			return
		}
		wrapped := binaryDocument([]byte{0xd1, 0, 0, 0, 1, 0, 0, 0, 2}, []byte{0x51, 'k'}, data)
		for _, input := range [][]byte{data, wrapped} {
			value, err := decodeBinaryPlist(input)
			if err != nil {
				continue
			}
			encoded, err := encodePlist(value)
			if err == nil {
				if _, err := decodePlist(encoded); err != nil {
					t.Fatal("accepted binary value cannot round trip through XML")
				}
			}
		}
	})
}

func FuzzPlist(f *testing.F) {
	f.Add([]byte("<plist><dict><key>Request</key><string>QueryType</string></dict></plist>"))
	f.Add([]byte("<plist><dict><key>Value</key><data>AAE=</data></dict></plist>"))
	f.Fuzz(func(t *testing.T, data []byte) {
		value, err := decodePlist(data)
		if err != nil {
			return
		}
		encoded, err := encodePlist(value)
		if err != nil {
			return
		}
		if _, err := decodePlist(encoded); err != nil {
			t.Fatal("encoder produced invalid document")
		}
	})
}
