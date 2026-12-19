package app

import (
	"encoding/binary"
	"unicode/utf16"
)

const (
	backupMBFileMaxBytes   = 64 << 10
	backupMBFileMaxObjects = 4096
)

// Manifest.db Files.file 列是 NSKeyedArchiver 归档的 MBFile；只取检查需要的三个字段。
type backupFileMetadata struct {
	Size          int64
	SizeKnown     bool
	Digest        []byte
	EncryptionKey []byte
}

// 有界的 bplist00 读取器：对象数、长度和引用都先校验；只按需解一层引用，不递归，不会因循环引用卡住。
type backupBplist struct {
	data    []byte
	end     uint64
	offsets []uint64
	refSize uint64
}

func readBackupBigEndian(b []byte) uint64 {
	var v uint64
	for _, c := range b {
		v = v<<8 | uint64(c)
	}
	return v
}

func newBackupBplist(data []byte) (*backupBplist, uint64, bool) {
	if len(data) < 8+32 || len(data) > backupMBFileMaxBytes || string(data[:8]) != "bplist00" {
		return nil, 0, false
	}
	trailer := data[len(data)-32:]
	offsetSize, refSize := uint64(trailer[6]), uint64(trailer[7])
	count := binary.BigEndian.Uint64(trailer[8:16])
	top := binary.BigEndian.Uint64(trailer[16:24])
	table := binary.BigEndian.Uint64(trailer[24:32])
	end := uint64(len(data) - 32)
	if offsetSize < 1 || offsetSize > 8 || refSize < 1 || refSize > 8 || count == 0 || count > backupMBFileMaxObjects || top >= count || table < 9 || table > end || count*offsetSize > end-table {
		return nil, 0, false
	}
	p := &backupBplist{data: data, end: table, offsets: make([]uint64, count), refSize: refSize}
	for i := range p.offsets {
		at := table + uint64(i)*offsetSize
		offset := readBackupBigEndian(data[at : at+offsetSize])
		if offset < 8 || offset >= table {
			return nil, 0, false
		}
		p.offsets[i] = offset
	}
	return p, top, true
}

// header 返回类型、元素数和负载起点；负载长度由调用方按类型确认不越界。
func (p *backupBplist) header(object uint64) (byte, uint64, uint64, bool) {
	if object >= uint64(len(p.offsets)) {
		return 0, 0, 0, false
	}
	at := p.offsets[object]
	marker := p.data[at]
	kind, count := marker>>4, uint64(marker&0x0f)
	at++
	switch kind {
	case 0x4, 0x5, 0x6, 0xa, 0xd:
		if count == 0x0f {
			if at >= p.end {
				return 0, 0, 0, false
			}
			size := p.data[at]
			if size>>4 != 0x1 || size&0x0f > 3 {
				return 0, 0, 0, false
			}
			n := uint64(1) << (size & 0x0f)
			if n > p.end-at-1 {
				return 0, 0, 0, false
			}
			count = readBackupBigEndian(p.data[at+1 : at+1+n])
			at += 1 + n
		}
		// 每个元素至少占一个字节，先排除超长计数，后续乘法不会溢出。
		if count > p.end-at {
			return 0, 0, 0, false
		}
	}
	return kind, count, at, true
}

func (p *backupBplist) payload(at, length uint64) ([]byte, bool) {
	if at > p.end || length > p.end-at {
		return nil, false
	}
	return p.data[at : at+length], true
}

func (p *backupBplist) integer(object uint64) (int64, bool) {
	kind, low, at, ok := p.header(object)
	if !ok || kind != 0x1 || low > 3 {
		return 0, false
	}
	b, ok := p.payload(at, 1<<low)
	if !ok {
		return 0, false
	}
	return int64(readBackupBigEndian(b)), true
}

func (p *backupBplist) uid(object uint64) (uint64, bool) {
	kind, low, at, ok := p.header(object)
	if !ok || kind != 0x8 || low > 7 {
		return 0, false
	}
	b, ok := p.payload(at, low+1)
	if !ok {
		return 0, false
	}
	return readBackupBigEndian(b), true
}

func (p *backupBplist) bytes(object uint64) ([]byte, bool) {
	kind, count, at, ok := p.header(object)
	if !ok || kind != 0x4 {
		return nil, false
	}
	return p.payload(at, count)
}

func (p *backupBplist) text(object uint64) (string, bool) {
	kind, count, at, ok := p.header(object)
	if !ok {
		return "", false
	}
	switch kind {
	case 0x5:
		b, ok := p.payload(at, count)
		return string(b), ok
	case 0x6:
		b, ok := p.payload(at, count*2)
		if !ok {
			return "", false
		}
		units := make([]uint16, count)
		for i := range units {
			units[i] = binary.BigEndian.Uint16(b[i*2:])
		}
		return string(utf16.Decode(units)), true
	}
	return "", false
}

func (p *backupBplist) refs(at, count uint64) ([]uint64, bool) {
	b, ok := p.payload(at, count*p.refSize)
	if !ok {
		return nil, false
	}
	out := make([]uint64, count)
	for i := range out {
		out[i] = readBackupBigEndian(b[uint64(i)*p.refSize : uint64(i+1)*p.refSize])
		if out[i] >= uint64(len(p.offsets)) {
			return nil, false
		}
	}
	return out, true
}

func (p *backupBplist) array(object uint64) ([]uint64, bool) {
	kind, count, at, ok := p.header(object)
	if !ok || kind != 0xa {
		return nil, false
	}
	return p.refs(at, count)
}

func (p *backupBplist) dict(object uint64) (map[string]uint64, bool) {
	kind, count, at, ok := p.header(object)
	if !ok || kind != 0xd {
		return nil, false
	}
	all, ok := p.refs(at, count*2)
	if !ok {
		return nil, false
	}
	out := make(map[string]uint64, count)
	for i := uint64(0); i < count; i++ {
		key, ok := p.text(all[i])
		if !ok {
			return nil, false
		}
		out[key] = all[count+i]
	}
	return out, true
}

func parseBackupFileMetadata(blob []byte) (backupFileMetadata, bool) {
	var meta backupFileMetadata
	p, top, ok := newBackupBplist(blob)
	if !ok {
		return meta, false
	}
	archive, ok := p.dict(top)
	if !ok {
		return meta, false
	}
	objectsRef, present := archive["$objects"]
	if !present {
		return meta, false
	}
	objects, ok := p.array(objectsRef)
	if !ok {
		return meta, false
	}
	topRef, present := archive["$top"]
	if !present {
		return meta, false
	}
	topDict, ok := p.dict(topRef)
	if !ok {
		return meta, false
	}
	rootRef, present := topDict["root"]
	if !present {
		return meta, false
	}
	resolve := func(ref uint64) (uint64, bool) {
		if id, ok := p.uid(ref); ok {
			if id >= uint64(len(objects)) {
				return 0, false
			}
			return objects[id], true
		}
		return ref, true
	}
	rootObject, ok := resolve(rootRef)
	if !ok {
		return meta, false
	}
	file, ok := p.dict(rootObject)
	if !ok {
		return meta, false
	}
	data := func(name string) []byte {
		ref, present := file[name]
		if !present {
			return nil
		}
		object, ok := resolve(ref)
		if !ok {
			return nil
		}
		if b, ok := p.bytes(object); ok {
			return b
		}
		wrapper, ok := p.dict(object)
		if !ok {
			return nil
		}
		inner, present := wrapper["NS.data"]
		if !present {
			return nil
		}
		if object, ok = resolve(inner); !ok {
			return nil
		}
		b, _ := p.bytes(object)
		return b
	}
	if ref, present := file["Size"]; present {
		if object, ok := resolve(ref); ok {
			if size, ok := p.integer(object); ok && size >= 0 {
				meta.Size, meta.SizeKnown = size, true
			}
		}
	}
	if digest := data("Digest"); len(digest) == 20 {
		meta.Digest = append([]byte(nil), digest...)
	}
	if key := data("EncryptionKey"); len(key) == 44 {
		meta.EncryptionKey = append([]byte(nil), key...)
	}
	return meta, true
}
