package app

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"strconv"
	"sync"
)

const (
	mediaThumbnailSource = 32 << 20
	mediaThumbnailPixels = 32_000_000
	mediaThumbnailHeader = "X-IPhoneBackup-Thumbnail"
	heicThumbnailMeta    = 4 << 20
	heicThumbnailData    = 2 << 20
	heicThumbnailProps   = 256 << 10
	historyLookupEntries = 8192
)

var errMediaThumbnail = errors.New("thumbnail unavailable")

// 一张 1200 万像素的照片解码要占几十兆内存，同时最多解两张，NAS 上翻相册不至于挤占备份。
var mediaThumbnailSlots = make(chan struct{}, 2)

type mediaThumbnail struct {
	data        []byte
	contentType string
	etag        string
}

func mediaThumbnailETag(key previewCacheKey, variant string) string {
	return `"` + hex.EncodeToString(key[:16]) + variant + `"`
}

// Revalidation always reaches the server, so a signed-out browser cannot reuse a
// stored thumbnail: the 304 is only issued behind the normal auth and source checks.
func writeMediaThumbnail(w http.ResponseWriter, r *http.Request, thumb *mediaThumbnail, revalidate bool) {
	header := w.Header()
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set(mediaThumbnailHeader, "1")
	if revalidate {
		header.Set("Cache-Control", "private, no-cache")
		header.Set("ETag", thumb.etag)
		if r.Header.Get("If-None-Match") == thumb.etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}
	header.Set("Content-Type", thumb.contentType)
	header.Set("Content-Length", strconv.Itoa(len(thumb.data)))
	if r.Method != http.MethodHead {
		w.Write(thumb.data)
	}
}

// Reports false when no thumbnail can be produced; the caller then serves the
// original exactly as before, so unsupported files keep their existing behaviour.
func (app *application) serveMediaThumbnail(w http.ResponseWriter, r *http.Request, key previewCacheKey, mimeType string, source io.ReaderAt, size int64, stable func() bool) bool {
	ready, embedded := mediaThumbnailETag(key, "-j1"), mediaThumbnailETag(key, "-h1")
	if known := r.Header.Get("If-None-Match"); known == ready || known == embedded {
		if !stable() {
			return false
		}
		writeMediaThumbnail(w, r, &mediaThumbnail{etag: known}, true)
		return true
	}
	if cached, err := app.previewCache.get(app.paths.ConfigsRoot, key); err == nil && cached != nil {
		if !stable() {
			return false
		}
		writeMediaThumbnail(w, r, &mediaThumbnail{data: cached, contentType: "image/jpeg", etag: ready}, true)
		return true
	}
	if size <= 0 || size > mediaThumbnailSource {
		return false
	}
	switch mimeType {
	case "image/jpeg", "image/png", "image/gif":
		select {
		case mediaThumbnailSlots <- struct{}{}:
			defer func() { <-mediaThumbnailSlots }()
		case <-r.Context().Done():
			return false
		}
		data := make([]byte, int(size))
		if _, err := io.ReadFull(io.NewSectionReader(source, 0, size), data); err != nil {
			return false
		}
		thumb, err := scaleMediaThumbnail(data)
		if err != nil || !stable() {
			return false
		}
		_ = app.previewCache.put(app.paths.ConfigsRoot, key, thumb)
		writeMediaThumbnail(w, r, &mediaThumbnail{data: thumb, contentType: "image/jpeg", etag: ready}, true)
		return true
	case "image/heic":
		thumb, err := heicEmbeddedThumbnail(source, size)
		if err != nil || !stable() {
			return false
		}
		writeMediaThumbnail(w, r, &mediaThumbnail{data: thumb, contentType: "image/heic", etag: embedded}, true)
		return true
	}
	return false
}

func jpegOrientation(data []byte) int {
	for at := 2; at+4 <= len(data) && data[at] == 0xff; {
		marker, length := data[at+1], int(binary.BigEndian.Uint16(data[at+2:]))
		if marker == 0xda || marker == 0xd9 || length < 2 || at+2+length > len(data) {
			return 1
		}
		segment := data[at+4 : at+2+length]
		at += 2 + length
		if marker != 0xe1 || len(segment) < 14 || string(segment[:6]) != "Exif\x00\x00" {
			continue
		}
		tiff := segment[6:]
		var order binary.ByteOrder = binary.BigEndian
		if string(tiff[:2]) == "II" {
			order = binary.LittleEndian
		} else if string(tiff[:2]) != "MM" {
			return 1
		}
		first := int(order.Uint32(tiff[4:]))
		if order.Uint16(tiff[2:]) != 42 || first < 8 || first+2 > len(tiff) {
			return 1
		}
		count := int(order.Uint16(tiff[first:]))
		for i := 0; i < count; i++ {
			entry := first + 2 + 12*i
			if entry+12 > len(tiff) {
				return 1
			}
			if order.Uint16(tiff[entry:]) == 0x0112 && order.Uint16(tiff[entry+2:]) == 3 {
				if value := int(order.Uint16(tiff[entry+8:])); value >= 1 && value <= 8 {
					return value
				}
				return 1
			}
		}
		return 1
	}
	return 1
}

func mediaThumbnailSampler(source image.Image) func(x, y int) (uint32, uint32, uint32) {
	switch img := source.(type) {
	case *image.YCbCr:
		return func(x, y int) (uint32, uint32, uint32) {
			luma, chroma := img.YOffset(x, y), img.COffset(x, y)
			r, g, b := color.YCbCrToRGB(img.Y[luma], img.Cb[chroma], img.Cr[chroma])
			return uint32(r), uint32(g), uint32(b)
		}
	case *image.Gray:
		return func(x, y int) (uint32, uint32, uint32) {
			value := uint32(img.GrayAt(x, y).Y)
			return value, value, value
		}
	}
	return func(x, y int) (uint32, uint32, uint32) {
		r, g, b, a := source.At(x, y).RGBA()
		white := 0xffff - a
		return (r + white) >> 8, (g + white) >> 8, (b + white) >> 8
	}
}

// Decodes with the standard library only and averages a 4x4 sample grid per
// output pixel; EXIF orientation is baked in because the JPEG output carries none.
func scaleMediaThumbnail(data []byte) ([]byte, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || int64(cfg.Width)*int64(cfg.Height) > mediaThumbnailPixels {
		return nil, errMediaThumbnail
	}
	source, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, errMediaThumbnail
	}
	orientation := 1
	if format == "jpeg" {
		orientation = jpegOrientation(data)
	}
	bounds := source.Bounds()
	sw, sh := bounds.Dx(), bounds.Dy()
	if sw < 1 || sh < 1 {
		return nil, errMediaThumbnail
	}
	tw, th := min(previewCacheMaxSide, sw), min(previewCacheMaxSide, sh)
	if sw >= sh {
		th = max(1, tw*sh/sw)
	} else {
		tw = max(1, th*sw/sh)
	}
	dw, dh := tw, th
	if orientation >= 5 {
		dw, dh = th, tw
	}
	sample := mediaThumbnailSampler(source)
	out := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < dh; y++ {
		for x := 0; x < dw; x++ {
			u, v := x, y
			switch orientation {
			case 2:
				u = tw - 1 - x
			case 3:
				u, v = tw-1-x, th-1-y
			case 4:
				v = th - 1 - y
			case 5:
				u, v = y, x
			case 6:
				u, v = y, th-1-x
			case 7:
				u, v = tw-1-y, th-1-x
			case 8:
				u, v = tw-1-y, x
			}
			x0, y0 := u*sw/tw, v*sh/th
			bw, bh := max(1, (u+1)*sw/tw-x0), max(1, (v+1)*sh/th-y0)
			var r, g, b uint32
			for j := 0; j < 4; j++ {
				sy := bounds.Min.Y + y0 + (2*j+1)*bh/8
				for i := 0; i < 4; i++ {
					cr, cg, cb := sample(bounds.Min.X+x0+(2*i+1)*bw/8, sy)
					r, g, b = r+cr, g+cg, b+cb
				}
			}
			at := out.PixOffset(x, y)
			out.Pix[at], out.Pix[at+1], out.Pix[at+2], out.Pix[at+3] = uint8(r/16), uint8(g/16), uint8(b/16), 255
		}
	}
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, out, &jpeg.Options{Quality: 80}); err != nil || encoded.Len() > previewCacheMaxJPEG {
		return nil, errMediaThumbnail
	}
	return encoded.Bytes(), nil
}

type heicBox struct {
	kind string
	raw  []byte
	body []byte
}

func heicBoxes(data []byte) ([]heicBox, error) {
	var boxes []heicBox
	for len(data) > 0 {
		if len(data) < 8 || len(boxes) >= 4096 {
			return nil, errMediaThumbnail
		}
		size, header := uint64(binary.BigEndian.Uint32(data)), 8
		if size == 1 {
			if len(data) < 16 {
				return nil, errMediaThumbnail
			}
			size, header = binary.BigEndian.Uint64(data[8:]), 16
		} else if size == 0 {
			size = uint64(len(data))
		}
		if size < uint64(header) || size > uint64(len(data)) {
			return nil, errMediaThumbnail
		}
		boxes = append(boxes, heicBox{kind: string(data[4:8]), raw: data[:size], body: data[header:size]})
		data = data[size:]
	}
	return boxes, nil
}

type heicCursor struct {
	data []byte
	bad  bool
}

func (c *heicCursor) uint(width int) uint64 {
	if width < 0 || width > 8 || len(c.data) < width {
		c.bad = true
		return 0
	}
	var value uint64
	for _, b := range c.data[:width] {
		value = value<<8 | uint64(b)
	}
	c.data = c.data[width:]
	return value
}

func heicBoxBytes(kind string, parts ...[]byte) []byte {
	size := 8
	for _, part := range parts {
		size += len(part)
	}
	out := binary.BigEndian.AppendUint32(make([]byte, 0, size), uint32(size))
	out = append(out, kind...)
	for _, part := range parts {
		out = append(out, part...)
	}
	return out
}

type heicExtent struct{ offset, length uint64 }

type heicAssociation struct {
	essential bool
	index     int
}

func heicItemSize(properties []heicBox, associations []heicAssociation) (width, height uint32) {
	for _, association := range associations {
		if association.index >= 1 && association.index <= len(properties) && properties[association.index-1].kind == "ispe" && len(properties[association.index-1].body) >= 12 {
			body := properties[association.index-1].body
			return binary.BigEndian.Uint32(body[4:]), binary.BigEndian.Uint32(body[8:])
		}
	}
	return 0, 0
}

// iPhone HEIC files carry a small HEVC thumbnail item next to the tiled master.
// Repackaging only that item as a single-image HEIC lets the browser decode a few
// kilobytes instead of downloading and decoding the full-resolution grid.
func heicEmbeddedThumbnail(source io.ReaderAt, size int64) ([]byte, error) {
	var meta []byte
	for offset, seen := int64(0), 0; meta == nil; seen++ {
		var header [16]byte
		if seen >= 32 || offset < 0 || offset+8 > size {
			return nil, errMediaThumbnail
		}
		n, err := source.ReadAt(header[:min(int64(len(header)), size-offset)], offset)
		if n < 8 || err != nil && !errors.Is(err, io.EOF) {
			return nil, errMediaThumbnail
		}
		length, start := int64(binary.BigEndian.Uint32(header[:])), int64(8)
		if length == 1 {
			if n < 16 || binary.BigEndian.Uint64(header[8:]) > uint64(size) {
				return nil, errMediaThumbnail
			}
			length, start = int64(binary.BigEndian.Uint64(header[8:])), 16
		} else if length == 0 {
			length = size - offset
		}
		if length < start || length > size-offset || seen == 0 && string(header[4:8]) != "ftyp" {
			return nil, errMediaThumbnail
		}
		if string(header[4:8]) != "meta" {
			offset += length
			continue
		}
		if length-start < 4 || length-start > heicThumbnailMeta {
			return nil, errMediaThumbnail
		}
		meta = make([]byte, int(length-start))
		if _, err := io.ReadFull(io.NewSectionReader(source, offset+start, length-start), meta); err != nil {
			return nil, errMediaThumbnail
		}
	}
	children, err := heicBoxes(meta[4:])
	if err != nil {
		return nil, err
	}
	find := func(boxes []heicBox, kind string) []byte {
		for _, box := range boxes {
			if box.kind == kind {
				return box.body
			}
		}
		return nil
	}
	versioned := func(body []byte) (int, *heicCursor) {
		if len(body) < 4 {
			return 0, &heicCursor{bad: true}
		}
		return int(body[0]), &heicCursor{data: body[4:]}
	}
	wide := func(version, threshold int) int {
		if version >= threshold {
			return 4
		}
		return 2
	}

	version, cursor := versioned(find(children, "pitm"))
	primary := cursor.uint(wide(version, 1))
	if cursor.bad {
		return nil, errMediaThumbnail
	}

	thumb, found := uint64(0), false
	version, cursor = versioned(find(children, "iref"))
	if cursor.bad {
		return nil, errMediaThumbnail
	}
	references, err := heicBoxes(cursor.data)
	if err != nil {
		return nil, err
	}
	for _, reference := range references {
		entry := &heicCursor{data: reference.body}
		from, count := entry.uint(wide(version, 1)), entry.uint(2)
		for i := uint64(0); i < count && !entry.bad; i++ {
			if to := entry.uint(wide(version, 1)); !entry.bad && reference.kind == "thmb" && to == primary && !found {
				thumb, found = from, true
			}
		}
	}
	if !found || thumb == primary {
		return nil, errMediaThumbnail
	}

	version, cursor = versioned(find(children, "iinf"))
	cursor.uint(wide(version, 1))
	if cursor.bad {
		return nil, errMediaThumbnail
	}
	infos, err := heicBoxes(cursor.data)
	if err != nil {
		return nil, err
	}
	coded := false
	for _, info := range infos {
		infoVersion, entry := versioned(info.body)
		if info.kind != "infe" || infoVersion < 2 {
			continue
		}
		id, protection := entry.uint(wide(infoVersion, 3)), entry.uint(2)
		if entry.bad || id != thumb {
			continue
		}
		coded = protection == 0 && len(entry.data) >= 4 && string(entry.data[:4]) == "hvc1"
	}
	if !coded {
		return nil, errMediaThumbnail
	}

	version, cursor = versioned(find(children, "iloc"))
	sizes := cursor.uint(2)
	offsetSize, lengthSize, baseSize, indexSize := int(sizes>>12&15), int(sizes>>8&15), int(sizes>>4&15), int(sizes&15)
	if version < 1 {
		indexSize = 0
	}
	items := cursor.uint(wide(version, 2))
	var extents []heicExtent
	method := uint64(0)
	for i := uint64(0); i < items && !cursor.bad && extents == nil; i++ {
		id, construction := cursor.uint(wide(version, 2)), uint64(0)
		if version >= 1 {
			construction = cursor.uint(2) & 15
		}
		reference, base, count := cursor.uint(2), cursor.uint(baseSize), cursor.uint(2)
		if id == thumb && (reference != 0 || count == 0 || count > 16) {
			return nil, errMediaThumbnail
		}
		for j := uint64(0); j < count && !cursor.bad; j++ {
			cursor.uint(indexSize)
			offset, length := cursor.uint(offsetSize), cursor.uint(lengthSize)
			if id == thumb {
				if offset > 1<<62 || base > 1<<62 {
					return nil, errMediaThumbnail
				}
				extents = append(extents, heicExtent{base + offset, length})
			}
		}
		if id == thumb {
			method = construction
		}
	}
	if cursor.bad || version > 2 || len(extents) == 0 || method > 1 {
		return nil, errMediaThumbnail
	}
	var payload []byte
	inline := find(children, "idat")
	for _, extent := range extents {
		if extent.length == 0 || extent.length > heicThumbnailData-uint64(len(payload)) {
			return nil, errMediaThumbnail
		}
		if method == 1 {
			if extent.offset > uint64(len(inline)) || extent.length > uint64(len(inline))-extent.offset {
				return nil, errMediaThumbnail
			}
			payload = append(payload, inline[extent.offset:extent.offset+extent.length]...)
			continue
		}
		if extent.offset > uint64(size) || extent.length > uint64(size)-extent.offset {
			return nil, errMediaThumbnail
		}
		part := make([]byte, int(extent.length))
		if _, err := io.ReadFull(io.NewSectionReader(source, int64(extent.offset), int64(extent.length)), part); err != nil {
			return nil, errMediaThumbnail
		}
		payload = append(payload, part...)
	}

	groups, err := heicBoxes(find(children, "iprp"))
	if err != nil {
		return nil, err
	}
	properties, err := heicBoxes(find(groups, "ipco"))
	if err != nil {
		return nil, err
	}
	linked := map[uint64][]heicAssociation{}
	for _, group := range groups {
		if group.kind != "ipma" || len(group.body) < 4 {
			continue
		}
		entry := &heicCursor{data: group.body[4:]}
		large := group.body[3]&1 != 0
		for i, entries := uint64(0), entry.uint(4); i < entries && !entry.bad; i++ {
			id := entry.uint(wide(int(group.body[0]), 1))
			for j, count := uint64(0), entry.uint(1); j < count && !entry.bad; j++ {
				association := heicAssociation{}
				if large {
					value := entry.uint(2)
					association.essential, association.index = value&0x8000 != 0, int(value&0x7fff)
				} else {
					value := entry.uint(1)
					association.essential, association.index = value&0x80 != 0, int(value&0x7f)
				}
				if id == thumb || id == primary {
					linked[id] = append(linked[id], association)
				}
			}
		}
		if entry.bad {
			return nil, errMediaThumbnail
		}
	}
	kindOf := func(association heicAssociation) string {
		if association.index < 1 || association.index > len(properties) {
			return ""
		}
		return properties[association.index-1].kind
	}
	selected := append([]heicAssociation(nil), linked[thumb]...)
	configured, oriented := false, false
	for _, association := range selected {
		switch kindOf(association) {
		case "hvcC":
			configured = true
		case "irot", "imir":
			oriented = true
		}
	}
	if !configured {
		return nil, errMediaThumbnail
	}
	if !oriented {
		// Some writers attach the rotation to the master only. Inherit it unless the
		// thumbnail was evidently stored already rotated (its aspect is swapped).
		pw, ph := heicItemSize(properties, linked[primary])
		tw, th := heicItemSize(properties, selected)
		if (pw > ph) == (tw > th) || pw == ph || tw == th {
			for _, association := range linked[primary] {
				if kind := kindOf(association); kind == "irot" || kind == "imir" {
					selected = append(selected, association)
				}
			}
		}
	}
	var packed, links []byte
	for _, association := range selected {
		if kindOf(association) == "" {
			continue
		}
		raw := properties[association.index-1].raw
		if len(packed)+len(raw) > heicThumbnailProps || len(links) >= 127 {
			return nil, errMediaThumbnail
		}
		packed = append(packed, raw...)
		link := byte(len(links) + 1)
		if association.essential {
			link |= 0x80
		}
		links = append(links, link)
	}

	zero := make([]byte, 12)
	ftyp := heicBoxBytes("ftyp", []byte("heic"), zero[:4], []byte("mif1heic"))
	hdlr := heicBoxBytes("hdlr", zero[:8], []byte("pict"), zero, zero[:1])
	pitm := heicBoxBytes("pitm", zero[:4], []byte{0, 1})
	iinf := heicBoxBytes("iinf", zero[:4], []byte{0, 1}, heicBoxBytes("infe", []byte{2, 0, 0, 0, 0, 1, 0, 0}, []byte("hvc1"), zero[:1]))
	iprp := heicBoxBytes("iprp", heicBoxBytes("ipco", packed), heicBoxBytes("ipma", zero[:4], []byte{0, 0, 0, 1, 0, 1, byte(len(links))}, links))
	const ilocSize = 30
	start := len(ftyp) + 12 + len(hdlr) + len(pitm) + ilocSize + len(iinf) + len(iprp) + 8
	location := binary.BigEndian.AppendUint32([]byte{0x44, 0, 0, 1, 0, 1, 0, 0, 0, 1}, uint32(start))
	location = binary.BigEndian.AppendUint32(location, uint32(len(payload)))
	iloc := heicBoxBytes("iloc", zero[:4], location)
	out := append(ftyp, heicBoxBytes("meta", zero[:4], hdlr, pitm, iloc, iinf, iprp)...)
	return append(out, heicBoxBytes("mdat", payload)...), nil
}

// Both values are pure functions of content already covered by the source
// fingerprint, so reusing them per fingerprint keeps every existing check while
// sparing each media request a plistutil and a sqlite3 process.
type historyLookupMemo struct {
	mu      sync.Mutex
	scope   string
	plain   bool
	entries map[string]historyFileEntry
}

func (memo *historyLookupMemo) enter(src backupIndexSource) {
	scope := src.Identity + "\x00" + src.Directory + "\x00" + src.Fingerprint
	if memo.scope != scope || memo.entries == nil {
		memo.scope, memo.plain, memo.entries = scope, false, map[string]historyFileEntry{}
	}
}

func (memo *historyLookupMemo) knownPlain(src backupIndexSource) bool {
	if src.Fingerprint == "" {
		return false
	}
	memo.mu.Lock()
	defer memo.mu.Unlock()
	memo.enter(src)
	return memo.plain
}

func (memo *historyLookupMemo) rememberPlain(src backupIndexSource) {
	if src.Fingerprint == "" {
		return
	}
	memo.mu.Lock()
	defer memo.mu.Unlock()
	memo.enter(src)
	memo.plain = true
}

func (memo *historyLookupMemo) entry(src backupIndexSource, id string) (historyFileEntry, bool) {
	if src.Fingerprint == "" {
		return historyFileEntry{}, false
	}
	memo.mu.Lock()
	defer memo.mu.Unlock()
	memo.enter(src)
	entry, ok := memo.entries[id]
	return entry, ok
}

func (memo *historyLookupMemo) remember(src backupIndexSource, entries ...historyFileEntry) {
	if src.Fingerprint == "" {
		return
	}
	memo.mu.Lock()
	defer memo.mu.Unlock()
	memo.enter(src)
	for _, entry := range entries {
		if len(memo.entries) >= historyLookupEntries {
			clear(memo.entries)
		}
		if entry.Flags == 1 && validHistoryFileID(entry.FileID) {
			memo.entries[entry.FileID] = entry
		}
	}
}
