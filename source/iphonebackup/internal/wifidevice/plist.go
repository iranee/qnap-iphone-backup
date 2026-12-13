package wifidevice

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

const maxMessageBytes = 1 << 20

var errPlist = errors.New("invalid device plist")

type plist map[string]any

type plistReader struct {
	decoder *xml.Decoder
	nodes   int
}

func (p *plistReader) next() (xml.Token, error) {
	for {
		t, err := p.decoder.Token()
		if err != nil {
			return nil, err
		}
		switch value := t.(type) {
		case xml.CharData:
			if strings.TrimSpace(string(value)) != "" {
				return nil, errPlist
			}
		case xml.Comment, xml.ProcInst, xml.Directive:
		default:
			return t, nil
		}
	}
}

func (p *plistReader) text(start xml.StartElement) (string, error) {
	var result strings.Builder
	for {
		t, err := p.decoder.Token()
		if err != nil {
			return "", err
		}
		switch value := t.(type) {
		case xml.CharData:
			result.Write(value)
		case xml.Comment:
		case xml.EndElement:
			if value.Name != start.Name {
				return "", errPlist
			}
			return result.String(), nil
		default:
			return "", errPlist
		}
	}
}

func (p *plistReader) value(start xml.StartElement, depth int) (any, error) {
	p.nodes++
	if depth > 32 || p.nodes > 16384 || start.Name.Space != "" {
		return nil, errPlist
	}
	switch start.Name.Local {
	case "dict", "array":
		values := plist{}
		items := []any{}
		for {
			t, err := p.next()
			if err != nil {
				return nil, err
			}
			if end, ok := t.(xml.EndElement); ok {
				if end.Name != start.Name {
					return nil, errPlist
				}
				if start.Name.Local == "dict" {
					return values, nil
				}
				return items, nil
			}
			child, ok := t.(xml.StartElement)
			if !ok {
				return nil, errPlist
			}
			key := ""
			if start.Name.Local == "dict" {
				if child.Name.Local != "key" || child.Name.Space != "" {
					return nil, errPlist
				}
				key, err = p.text(child)
				if err != nil {
					return nil, err
				}
				if _, exists := values[key]; exists {
					return nil, errPlist
				}
				t, err = p.next()
				if err != nil {
					return nil, err
				}
				child, ok = t.(xml.StartElement)
				if !ok {
					return nil, errPlist
				}
			}
			value, err := p.value(child, depth+1)
			if err != nil {
				return nil, err
			}
			if start.Name.Local == "dict" {
				values[key] = value
			} else {
				items = append(items, value)
			}
		}
	default:
		text, err := p.text(start)
		if err != nil {
			return nil, err
		}
		switch start.Name.Local {
		case "string":
			return text, nil
		case "true", "false":
			if strings.TrimSpace(text) != "" {
				return nil, errPlist
			}
			return start.Name.Local == "true", nil
		case "integer":
			text = strings.TrimSpace(text)
			if strings.HasPrefix(text, "-") {
				return strconv.ParseInt(text, 10, 64)
			}
			return strconv.ParseUint(text, 10, 64)
		case "real":
			value, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
			if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
				return nil, errPlist
			}
			return value, nil
		case "data":
			return base64.StdEncoding.DecodeString(strings.Join(strings.Fields(text), ""))
		case "date":
			return time.Parse(time.RFC3339, strings.TrimSpace(text))
		default:
			return nil, errPlist
		}
	}
}

func decodePlist(data []byte) (plist, error) {
	if len(data) == 0 || len(data) > maxMessageBytes {
		return nil, errPlist
	}
	p := plistReader{decoder: xml.NewDecoder(bytes.NewReader(data))}
	t, err := p.next()
	root, ok := t.(xml.StartElement)
	if err != nil || !ok || root.Name.Local != "plist" || root.Name.Space != "" {
		return nil, errPlist
	}
	t, err = p.next()
	start, ok := t.(xml.StartElement)
	if err != nil || !ok || start.Name.Local != "dict" {
		return nil, errPlist
	}
	value, err := p.value(start, 1)
	if err != nil {
		return nil, errPlist
	}
	t, err = p.next()
	end, ok := t.(xml.EndElement)
	if err != nil || !ok || end.Name != root.Name {
		return nil, errPlist
	}
	if _, err = p.next(); !errors.Is(err, io.EOF) {
		return nil, errPlist
	}
	return value.(plist), nil
}

type binaryPlistReader struct {
	data       []byte
	offsets    []uint64
	ends       map[uint64]uint64
	active     []bool
	refSize    uint64
	nodes      int
	valueBytes uint64
}

func plistUint(data []byte) uint64 {
	var value uint64
	for _, b := range data {
		value = value<<8 | uint64(b)
	}
	return value
}

// DecodeBinaryPlist 解码根节点为字典的二进制属性表，沿用本包的大小与节点上限。
func DecodeBinaryPlist(data []byte) (map[string]any, error) {
	return decodeBinaryPlist(data)
}

func decodeBinaryPlist(data []byte) (plist, error) {
	if len(data) < 40 || len(data) > maxMessageBytes || string(data[:8]) != "bplist00" {
		return nil, errPlist
	}
	trailer := data[len(data)-32:]
	offsetSize, refSize := uint64(trailer[6]), uint64(trailer[7])
	validSize := func(size uint64) bool { return size == 1 || size == 2 || size == 4 || size == 8 }
	if !validSize(offsetSize) || !validSize(refSize) {
		return nil, errPlist
	}
	count, root, table := plistUint(trailer[8:16]), plistUint(trailer[16:24]), plistUint(trailer[24:32])
	end := uint64(len(data) - 32)
	if count == 0 || count > 16384 || root >= count || table < 8 || table > end || count*offsetSize != end-table {
		return nil, errPlist
	}
	p := binaryPlistReader{data: data, offsets: make([]uint64, count), ends: make(map[uint64]uint64, count), active: make([]bool, count), refSize: refSize}
	for i := range p.offsets {
		pos := table + uint64(i)*offsetSize
		offset := plistUint(data[pos : pos+offsetSize])
		if offset < 8 || offset >= table {
			return nil, errPlist
		}
		p.offsets[i] = offset
	}
	ordered := append([]uint64(nil), p.offsets...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i] < ordered[j] })
	for i, offset := range ordered {
		next := table
		if i+1 < len(ordered) {
			next = ordered[i+1]
		}
		if offset == next {
			return nil, errPlist
		}
		p.ends[offset] = next
	}
	value, err := p.object(root, 1)
	result, ok := value.(plist)
	if err != nil || !ok {
		return nil, errPlist
	}
	return result, nil
}

func (p *binaryPlistReader) length(marker byte, pos, end uint64) (uint64, uint64, error) {
	count := uint64(marker & 15)
	if count < 15 {
		return count, pos, nil
	}
	if pos >= end || p.data[pos]>>4 != 1 || p.data[pos]&15 > 3 {
		return 0, 0, errPlist
	}
	size := uint64(1) << (p.data[pos] & 15)
	pos++
	if size > end-pos {
		return 0, 0, errPlist
	}
	return plistUint(p.data[pos : pos+size]), pos + size, nil
}

func (p *binaryPlistReader) object(index uint64, depth int) (any, error) {
	p.nodes++
	if index >= uint64(len(p.offsets)) || depth > 32 || p.nodes > 16384 || p.active[index] {
		return nil, errPlist
	}
	p.active[index] = true
	defer func() { p.active[index] = false }()
	offset := p.offsets[index]
	end, marker := p.ends[offset], p.data[offset]
	pos := offset + 1
	switch marker >> 4 {
	case 0:
		if marker == 8 || marker == 9 {
			return marker == 9, nil
		}
	case 1:
		if marker&15 > 4 {
			return nil, errPlist
		}
		size := uint64(1) << (marker & 15)
		if size > end-pos {
			return nil, errPlist
		}
		if size == 16 {
			if plistUint(p.data[pos:pos+8]) != 0 {
				return nil, errPlist
			}
			return plistUint(p.data[pos+8 : pos+16]), nil
		}
		n := plistUint(p.data[pos : pos+size])
		if size == 8 && n > math.MaxInt64 {
			return int64(n), nil
		}
		return n, nil
	case 2, 3:
		if marker != 0x22 && marker != 0x23 && marker != 0x33 {
			return nil, errPlist
		}
		size := uint64(1) << (marker & 15)
		if size > end-pos {
			return nil, errPlist
		}
		bits := plistUint(p.data[pos : pos+size])
		n := math.Float64frombits(bits)
		if size == 4 {
			n = float64(math.Float32frombits(uint32(bits)))
		}
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return nil, errPlist
		}
		if marker == 0x33 {
			if n < -62135596800-978307200 || n >= 253402300800-978307200 {
				return nil, errPlist
			}
			seconds, fraction := math.Modf(n)
			return time.Unix(int64(seconds)+978307200, int64(fraction*1e9)).UTC(), nil
		}
		return n, nil
	case 4, 5, 6, 10, 13:
		count, start, err := p.length(marker, pos, end)
		if err != nil {
			return nil, err
		}
		pos = start
		kind := marker >> 4
		if kind == 10 || kind == 13 {
			multiplier := p.refSize
			if kind == 13 {
				multiplier *= 2
			}
			if count > 16384 || count > (end-pos)/multiplier {
				return nil, errPlist
			}
			ref := func(at uint64) uint64 { return plistUint(p.data[at : at+p.refSize]) }
			if kind == 10 {
				values := make([]any, 0, count)
				for i := uint64(0); i < count; i++ {
					value, err := p.object(ref(pos+i*p.refSize), depth+1)
					if err != nil {
						return nil, err
					}
					values = append(values, value)
				}
				return values, nil
			}
			values := plist{}
			for i := uint64(0); i < count; i++ {
				key, err := p.object(ref(pos+i*p.refSize), depth+1)
				text, ok := key.(string)
				if err != nil || !ok {
					return nil, errPlist
				}
				if _, exists := values[text]; exists {
					return nil, errPlist
				}
				value, err := p.object(ref(pos+(count+i)*p.refSize), depth+1)
				if err != nil {
					return nil, err
				}
				values[text] = value
			}
			return values, nil
		}
		width := uint64(1)
		if kind == 6 {
			width = 2
		}
		if count > (end-pos)/width || count > (maxMessageBytes-p.valueBytes)/width {
			return nil, errPlist
		}
		p.valueBytes += count * width
		raw := p.data[pos : pos+count*width]
		if kind == 4 {
			return bytes.Clone(raw), nil
		}
		if kind == 5 {
			for _, b := range raw {
				if b > 127 {
					return nil, errPlist
				}
			}
			return string(raw), nil
		}
		words := make([]uint16, count)
		for i := range words {
			words[i] = binary.BigEndian.Uint16(raw[i*2:])
		}
		for i := 0; i < len(words); i++ {
			if words[i] >= 0xd800 && words[i] <= 0xdbff {
				if i+1 >= len(words) || words[i+1] < 0xdc00 || words[i+1] > 0xdfff {
					return nil, errPlist
				}
				i++
			} else if words[i] >= 0xdc00 && words[i] <= 0xdfff {
				return nil, errPlist
			}
		}
		return string(utf16.Decode(words)), nil
	}
	return nil, errPlist
}

type plistBuffer struct{ bytes.Buffer }

func (b *plistBuffer) Write(data []byte) (int, error) {
	if len(data) > maxMessageBytes-b.Len() {
		return 0, errPlist
	}
	return b.Buffer.Write(data)
}

func encodePlist(value plist) ([]byte, error) {
	var buffer plistBuffer
	encoder := xml.NewEncoder(&buffer)
	// libimobiledevice 以 <?xml 前缀识别控制报文，不能只输出 plist 根节点。
	if err := encoder.EncodeToken(xml.ProcInst{Target: "xml", Inst: []byte(`version="1.0" encoding="UTF-8"`)}); err != nil {
		return nil, err
	}
	root := xml.StartElement{Name: xml.Name{Local: "plist"}, Attr: []xml.Attr{{Name: xml.Name{Local: "version"}, Value: "1.0"}}}
	if err := encoder.EncodeToken(root); err != nil {
		return nil, err
	}
	if err := encodeValue(encoder, value, 1); err != nil {
		return nil, err
	}
	if err := encoder.EncodeToken(root.End()); err != nil {
		return nil, err
	}
	if err := encoder.Flush(); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

func encodeValue(e *xml.Encoder, value any, depth int) error {
	if depth > 32 {
		return errPlist
	}
	name, text := "", ""
	switch v := value.(type) {
	case plist:
		name = "dict"
	case []any:
		name = "array"
	case string:
		name, text = "string", v
	case bool:
		name = strconv.FormatBool(v)
	case uint64:
		name, text = "integer", strconv.FormatUint(v, 10)
	case int64:
		name, text = "integer", strconv.FormatInt(v, 10)
	case []byte:
		if len(v) > maxMessageBytes {
			return errPlist
		}
		name, text = "data", base64.StdEncoding.EncodeToString(v)
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return errPlist
		}
		name, text = "real", strconv.FormatFloat(v, 'g', -1, 64)
	case time.Time:
		name, text = "date", v.UTC().Format(time.RFC3339)
	default:
		return errPlist
	}
	start := xml.StartElement{Name: xml.Name{Local: name}}
	if err := e.EncodeToken(start); err != nil {
		return err
	}
	switch v := value.(type) {
	case plist:
		keys := make([]string, 0, len(v))
		for key := range v {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			if err := e.EncodeElement(key, xml.StartElement{Name: xml.Name{Local: "key"}}); err != nil {
				return err
			}
			if err := encodeValue(e, v[key], depth+1); err != nil {
				return err
			}
		}
	case []any:
		for _, item := range v {
			if err := encodeValue(e, item, depth+1); err != nil {
				return err
			}
		}
	default:
		if err := e.EncodeToken(xml.CharData(text)); err != nil {
			return err
		}
	}
	return e.EncodeToken(start.End())
}

func readMessage(r io.Reader) (plist, error) {
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return nil, err
	}
	size := binary.BigEndian.Uint32(header[:])
	if size == 0 || size > maxMessageBytes {
		return nil, errPlist
	}
	body := make([]byte, size)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, err
	}
	return decodePlist(body)
}

func writeMessage(w io.Writer, value plist) error {
	body, err := encodePlist(value)
	if err != nil {
		return err
	}
	var header [4]byte
	binary.BigEndian.PutUint32(header[:], uint32(len(body)))
	for _, part := range [][]byte{header[:], body} {
		for len(part) > 0 {
			n, err := w.Write(part)
			if err != nil {
				return err
			}
			if n == 0 {
				return io.ErrShortWrite
			}
			part = part[n:]
		}
	}
	return nil
}
