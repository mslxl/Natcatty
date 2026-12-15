package engine

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"strings"
)

type AssetBegin struct {
	Owner      string `json:"owner"`
	AssetID    string `json:"assetId"`
	Ref        string `json:"ref"`
	ChunkBytes int    `json:"chunkBytes"`
}

type AssetCommit struct {
	Ref    string `json:"ref"`
	MIME   string `json:"mime"`
	Size   int    `json:"size"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	SHA256 string `json:"sha256"`
}

func (e *Engine) BeginAsset(noteID, mimeHint string, size, width, height int) (AssetBegin, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.ready(); err != nil {
		return AssetBegin{}, err
	}
	if _, err := e.mustNote(noteID); err != nil {
		return AssetBegin{}, err
	}
	if size <= 0 || size > MaxImageBytes {
		return AssetBegin{}, fail(KindTooLarge, "one image may be at most 4 MiB")
	}
	if width < 0 || height < 0 || width > MaxAssetSide || height > MaxAssetSide {
		return AssetBegin{}, fail(KindTooLarge, "declared image dimensions exceed the limit")
	}
	if e.upload != nil {
		if err := e.expireUpload(); err != nil {
			return AssetBegin{}, err
		}
		if e.upload != nil {
			return AssetBegin{}, fail(KindBusy, "another image upload is in progress")
		}
	}
	used, err := e.assetBytesUsed()
	if err != nil {
		return AssetBegin{}, err
	}
	if used+size > MaxAssetTotalBytes {
		return AssetBegin{}, fail(KindQuota, "committed Note images would exceed 24 MiB")
	}
	assetID, err := e.randomHex(16)
	if err != nil {
		return AssetBegin{}, err
	}
	owner := ownerOf(noteID)
	e.upload = &upload{
		Owner: owner, AssetID: assetID, NoteID: noteID, Size: size,
		Bytes: make([]byte, 0, size), CreatedAt: e.nextTimestamp(),
	}
	return AssetBegin{
		Owner: owner, AssetID: assetID, Ref: assetRef(owner, assetID),
		ChunkBytes: MaxBridgeAssetChunk,
	}, nil
}

func (e *Engine) WriteAsset(owner, assetID string, offset int, data []byte) (int, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.ready(); err != nil {
		return 0, err
	}
	if err := e.requireUpload(owner, assetID); err != nil {
		return 0, err
	}
	if len(data) == 0 || len(data) > MaxBridgeAssetChunk {
		return 0, fail(KindTooLarge, "image chunk must be 1 to %d bytes", MaxBridgeAssetChunk)
	}
	if offset != len(e.upload.Bytes) {
		return 0, fail(KindBadRequest, "image chunk offset must be %d", len(e.upload.Bytes))
	}
	if len(e.upload.Bytes)+len(data) > e.upload.Size {
		return 0, fail(KindBadRequest, "image bytes exceed the size declared at begin")
	}
	e.upload.Bytes = append(e.upload.Bytes, data...)
	return len(data), nil
}

func (e *Engine) CommitAsset(owner, assetID string, size, width, height int) (AssetCommit, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.ready(); err != nil {
		return AssetCommit{}, err
	}
	if err := e.requireUpload(owner, assetID); err != nil {
		return AssetCommit{}, err
	}
	upload := e.upload
	e.upload = nil
	if size != upload.Size || size != len(upload.Bytes) || size <= 0 || size > MaxImageBytes {
		return AssetCommit{}, fail(KindBadRequest, "committed image size does not match the upload")
	}
	mime, actualWidth, actualHeight, err := inspectImage(upload.Bytes)
	if err != nil {
		return AssetCommit{}, err
	}
	if (width != 0 && width != actualWidth) || (height != 0 && height != actualHeight) {
		return AssetCommit{}, fail(KindBadRequest, "declared image dimensions do not match the bytes")
	}
	if err := validateDimensions(actualWidth, actualHeight); err != nil {
		return AssetCommit{}, err
	}
	used, err := e.assetBytesUsed()
	if err != nil {
		return AssetCommit{}, err
	}
	if used+size > MaxAssetTotalBytes {
		return AssetCommit{}, fail(KindQuota, "committed Note images would exceed 24 MiB")
	}
	metaKey := assetMetaKey(owner, assetID)
	if _, exists, err := e.get(metaKey); err != nil {
		return AssetCommit{}, err
	} else if exists {
		return AssetCommit{}, fail(KindConflict, "asset already exists")
	}
	chunks := (size + (1 << 20) - 1) / (1 << 20)
	meta := AssetMeta{
		Version: 1, NoteID: upload.NoteID, MIME: mime, Size: size,
		Width: actualWidth, Height: actualHeight, Chunks: chunks,
		SHA256: sha256Hex(upload.Bytes), CreatedAt: e.nextTimestamp(),
	}
	written := make([]string, 0, chunks)
	for index := 0; index < chunks; index++ {
		start := index << 20
		end := start + (1 << 20)
		if end > len(upload.Bytes) {
			end = len(upload.Bytes)
		}
		key := assetBytesKey(owner, assetID, index)
		if err := e.set(key, upload.Bytes[start:end]); err != nil {
			for _, previous := range written {
				_ = e.ignoreMissingDelete(previous)
			}
			return AssetCommit{}, err
		}
		written = append(written, key)
	}
	data, err := encode(meta)
	if err != nil {
		for _, key := range written {
			_ = e.ignoreMissingDelete(key)
		}
		return AssetCommit{}, err
	}
	if err := e.set(metaKey, data); err != nil {
		for _, key := range written {
			_ = e.ignoreMissingDelete(key)
		}
		return AssetCommit{}, err
	}
	return AssetCommit{
		Ref: assetRef(owner, assetID), MIME: meta.MIME, Size: meta.Size,
		Width: meta.Width, Height: meta.Height, SHA256: meta.SHA256,
	}, nil
}

func (e *Engine) AbortAsset(owner, assetID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.ready(); err != nil {
		return err
	}
	if err := e.requireUpload(owner, assetID); err != nil {
		return err
	}
	e.upload = nil
	return nil
}

func (e *Engine) StatAsset(owner, assetID string) (AssetStat, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.ready(); err != nil {
		return AssetStat{}, err
	}
	meta, err := e.readAsset(owner, assetID)
	if err != nil {
		return AssetStat{}, err
	}
	if err := e.validateAssetBytes(owner, assetID, meta); err != nil {
		return AssetStat{}, err
	}
	return AssetStat{
		MIME: meta.MIME, Size: meta.Size, Width: meta.Width, Height: meta.Height,
		SHA256: meta.SHA256,
	}, nil
}

func (e *Engine) ReadAsset(owner, assetID string, offset, length int) ([]byte, bool, string, int, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.ready(); err != nil {
		return nil, false, "", 0, err
	}
	if offset < 0 || length <= 0 || length > MaxBridgeAssetChunk {
		return nil, false, "", 0, fail(KindBadRequest, "image read range is invalid")
	}
	meta, err := e.readAsset(owner, assetID)
	if err != nil {
		return nil, false, "", 0, err
	}
	if offset > meta.Size {
		return nil, false, "", 0, fail(KindBadRequest, "image offset is past the end")
	}
	if err := e.validateAssetBytes(owner, assetID, meta); err != nil {
		return nil, false, "", 0, err
	}
	end := offset + length
	if end > meta.Size {
		end = meta.Size
	}
	data := make([]byte, 0, end-offset)
	for chunk := offset >> 20; chunk <= (end-1)>>20; chunk++ {
		value, ok, err := e.get(assetBytesKey(owner, assetID, chunk))
		if err != nil {
			return nil, false, "", 0, err
		}
		if !ok {
			return nil, false, "", 0, fail(KindCorrupt, "asset chunk is missing")
		}
		chunkStart := chunk << 20
		expected := 1 << 20
		if remaining := meta.Size - chunkStart; remaining < expected {
			expected = remaining
		}
		if len(value) != expected {
			return nil, false, "", 0, fail(KindCorrupt, "asset chunk is truncated")
		}
		from := offset - chunkStart
		if from < 0 {
			from = 0
		}
		to := end - chunkStart
		if to > len(value) {
			to = len(value)
		}
		if from < 0 || to < from || to > len(value) {
			return nil, false, "", 0, fail(KindCorrupt, "asset chunk is truncated")
		}
		data = append(data, value[from:to]...)
	}
	return data, end == meta.Size, meta.MIME, meta.Size, nil
}

func (e *Engine) readAsset(owner, assetID string) (AssetMeta, error) {
	if !validOwner(owner) || !validAssetID(assetID) {
		return AssetMeta{}, fail(KindBadRequest, "asset identifier is invalid")
	}
	data, ok, err := e.get(assetMetaKey(owner, assetID))
	if err != nil {
		return AssetMeta{}, err
	}
	if !ok {
		return AssetMeta{}, fail(KindNotFound, "image asset does not exist")
	}
	var meta AssetMeta
	if err := decode(data, &meta); err != nil {
		return AssetMeta{}, err
	}
	if meta.Version != 1 || !validID(meta.NoteID) || meta.Size <= 0 || meta.Size > MaxImageBytes ||
		meta.Chunks != (meta.Size+(1<<20)-1)/(1<<20) || !validHash(meta.SHA256) {
		return AssetMeta{}, fail(KindCorrupt, "image metadata is invalid")
	}
	if err := validateDimensions(meta.Width, meta.Height); err != nil {
		return AssetMeta{}, fail(KindCorrupt, "stored image dimensions are invalid")
	}
	return meta, nil
}

func (e *Engine) requireUpload(owner, assetID string) error {
	if err := e.expireUpload(); err != nil {
		return err
	}
	if e.upload == nil || e.upload.Owner != owner || e.upload.AssetID != assetID {
		return fail(KindNotFound, "image upload does not exist")
	}
	return nil
}

func (e *Engine) expireUpload() error {
	if e.upload != nil && e.nextTimestamp()-e.upload.CreatedAt > 5*60*1_000_000_000 {
		e.upload = nil
	}
	return nil
}

func (e *Engine) assetBytesUsed() (int, error) {
	total := 0
	err := e.walk("am.", func(key string) error {
		rest := strings.TrimPrefix(key, "am.")
		parts := strings.Split(rest, ".")
		if len(parts) != 2 {
			return nil
		}
		meta, err := e.readAsset(parts[0], parts[1])
		if err != nil {
			if kindOf(err) == KindCorrupt {
				return nil
			}
			return err
		}
		total += meta.Size
		return nil
	})
	return total, err
}

func (e *Engine) deleteAssetPrefix(owner string) error {
	if err := e.walk("am."+owner+".", func(key string) error {
		rest := strings.TrimPrefix(key, "am."+owner+".")
		meta, err := e.readAsset(owner, rest)
		if err == nil {
			if err := e.delete(key); err != nil {
				return err
			}
			if err := e.deleteAssetBytes(owner, rest, meta.Chunks); err != nil {
				return err
			}
			return nil
		}
		if kindOf(err) != KindCorrupt && kindOf(err) != KindNotFound {
			return err
		}
		if err := e.ignoreMissingDelete(key); err != nil {
			return err
		}
		if err := e.deleteAssetBytes(owner, rest, 4); err != nil {
			return err
		}
		return nil
	}); err != nil {
		return err
	}
	return e.walk("ab."+owner+".", func(key string) error {
		return e.ignoreMissingDelete(key)
	})
}

func (e *Engine) deleteAssetBytes(owner, assetID string, chunks int) error {
	if chunks < 0 || chunks > 4 {
		chunks = 4
	}
	for index := 0; index < chunks; index++ {
		if err := e.ignoreMissingDelete(assetBytesKey(owner, assetID, index)); err != nil {
			return err
		}
	}
	return nil
}

func assetRef(owner, assetID string) string {
	return "natcatty-asset://" + owner + "/" + assetID
}

func validOwner(value string) bool {
	if len(value) != 32 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func validAssetID(value string) bool {
	if len(value) != 32 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func validateDimensions(width, height int) error {
	if width <= 0 || height <= 0 || width > MaxAssetSide || height > MaxAssetSide {
		return fail(KindTooLarge, "image dimensions exceed 16384 pixels on a side")
	}
	if int64(width)*int64(height) > MaxAssetPixels {
		return fail(KindTooLarge, "image exceeds 50 megapixels")
	}
	return nil
}

func inspectImage(data []byte) (string, int, int, error) {
	switch {
	case len(data) >= 24 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}):
		return "image/png", int(binary.BigEndian.Uint32(data[16:20])), int(binary.BigEndian.Uint32(data[20:24])), nil
	case len(data) >= 10 && (bytes.Equal(data[:6], []byte("GIF87a")) || bytes.Equal(data[:6], []byte("GIF89a"))):
		return "image/gif", int(binary.LittleEndian.Uint16(data[6:8])), int(binary.LittleEndian.Uint16(data[8:10])), nil
	case len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff:
		width, height, err := inspectJPEG(data)
		return "image/jpeg", width, height, err
	case len(data) >= 30 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")):
		width, height, err := inspectWebP(data)
		return "image/webp", width, height, err
	case len(data) >= 32 && bytes.Equal(data[4:8], []byte("ftyp")) &&
		(bytes.Contains(data[8:minInt(len(data), 32)], []byte("avif")) ||
			bytes.Contains(data[8:minInt(len(data), 32)], []byte("avis"))):
		width, height, err := inspectAVIF(data)
		return "image/avif", width, height, err
	default:
		return "", 0, 0, fail(KindUnsupportedType, "only PNG, JPEG, GIF, WebP, and AVIF images are supported")
	}
}

func inspectJPEG(data []byte) (int, int, error) {
	for index := 2; index+4 <= len(data); {
		if data[index] != 0xff {
			index++
			continue
		}
		for index < len(data) && data[index] == 0xff {
			index++
		}
		if index >= len(data) {
			break
		}
		marker := data[index]
		index++
		if marker == 0xd8 || marker == 0xd9 || (marker >= 0xd0 && marker <= 0xd7) {
			continue
		}
		if index+2 > len(data) {
			break
		}
		length := int(binary.BigEndian.Uint16(data[index : index+2]))
		if length < 2 || index+length > len(data) {
			break
		}
		if marker >= 0xc0 && marker <= 0xcf && marker != 0xc4 && marker != 0xc8 && marker != 0xcc {
			if length < 7 {
				break
			}
			height := int(binary.BigEndian.Uint16(data[index+3 : index+5]))
			width := int(binary.BigEndian.Uint16(data[index+5 : index+7]))
			return width, height, nil
		}
		index += length
	}
	return 0, 0, fail(KindCorrupt, "JPEG dimensions could not be read")
}

func inspectWebP(data []byte) (int, int, error) {
	chunk := string(data[12:16])
	switch chunk {
	case "VP8X":
		if len(data) < 30 {
			break
		}
		width := 1 + int(data[24]) + int(data[25])<<8 + int(data[26])<<16
		height := 1 + int(data[27]) + int(data[28])<<8 + int(data[29])<<16
		return width, height, nil
	case "VP8 ":
		if len(data) >= 30 && data[23] == 0x9d && data[24] == 0x01 && data[25] == 0x2a {
			width := int(binary.LittleEndian.Uint16(data[26:28]) & 0x3fff)
			height := int(binary.LittleEndian.Uint16(data[28:30]) & 0x3fff)
			return width, height, nil
		}
	case "VP8L":
		if len(data) >= 25 && data[20] == 0x2f {
			bits := binary.LittleEndian.Uint32(data[21:25])
			return int(bits&0x3fff) + 1, int((bits>>14)&0x3fff) + 1, nil
		}
	}
	return 0, 0, fail(KindCorrupt, "WebP dimensions could not be read")
}

func inspectAVIF(data []byte) (int, int, error) {
	for index := 0; index+20 <= len(data); index++ {
		if string(data[index:index+4]) != "ispe" {
			continue
		}
		width := int(binary.BigEndian.Uint32(data[index+8 : index+12]))
		height := int(binary.BigEndian.Uint32(data[index+12 : index+16]))
		if width > 0 && height > 0 {
			return width, height, nil
		}
	}
	return 0, 0, fail(KindCorrupt, "AVIF dimensions could not be read")
}

func minInt(left, right int) int {
	if left < right {
		return left
	}
	return right
}
