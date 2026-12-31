package messaging

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/AlonaBot/AlonaBot/sdk/media"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// inlineMarker 在入站授权有效时读取直发和引用的附件，文件片段可承载任一附件模态。
func (input *conversationInput) inlineMarker(ctx context.Context, at, segment string) string {
	marker := "[" + segment + " " + at
	if input.forwarded {
		return marker
	}
	if len(input.modalities) == 0 {
		return marker + " (model unsupported)"
	}
	source := input.Attachments[at]
	if source.Incoming == nil || source.Incoming.Readability != message.Readable {
		return marker + " (read failed)"
	}
	reason, err := input.retainInline(ctx, source, marker)
	if err != nil {
		slog.Warn("Agent could not read an inline attachment", "path", at, "error", turnImageError(source, err))
		return marker + " (read failed)"
	}
	if reason != "" {
		return marker + " (" + reason + ")"
	}
	return marker
}

// retainInline 读完并关闭媒体流后才计入额度。格式或额度限制交给各输入入口决定如何展示。
func (input *conversationInput) retainInline(ctx context.Context, source message.MediaSource, marker string) (string, error) {
	reader, err := media.Open(ctx, source)
	if err != nil {
		return "", err
	}
	part := provider.InlineAttachment{Marker: marker}
	reason, err := input.readInline(reader, &part)
	if err = errors.Join(err, reader.Close()); err != nil || reason != "" {
		return reason, err
	}
	input.inlineUsed += len(part.Bytes)
	input.Inline = append(input.Inline, part)
	return "", nil
}

// http.DetectContentType 只看前 512 字节，Ogg 和 WebM 的编码标识可能更靠后，探测窗口取 8 KiB。
const inlineProbe = 8 << 10

// readInline 先按内容筛选模态，再续读到本条消息剩余额度外一个字节。
func (input *conversationInput) readInline(reader io.Reader, part *provider.InlineAttachment) (string, error) {
	remaining := provider.InlineLimit - input.inlineUsed
	limited := io.LimitReader(reader, int64(remaining)+1)
	var b bytes.Buffer
	if _, err := b.ReadFrom(io.LimitReader(limited, inlineProbe)); err != nil {
		return "", err
	}
	if b.Len() > remaining {
		return "too large", nil
	}
	part.MediaType = inlineMIME(b.Bytes())
	if part.MediaType == "" {
		return "format unsupported", nil
	}
	if !input.modalities[part.Modality()] {
		return "model unsupported", nil
	}
	if _, err := b.ReadFrom(limited); err != nil {
		return "", err
	}
	if b.Len() > remaining {
		return "too large", nil
	}
	part.Bytes = b.Bytes()
	return "", nil
}

// inlineMIME 先区分共享容器和帧同步头的格式，再采用标准库识别的受支持类型。
func inlineMIME(b []byte) string {
	if len(b) >= 12 && string(b[4:8]) == "ftyp" {
		switch string(b[8:12]) {
		case "M4A ":
			return "audio/m4a"
		case "qt  ":
			return "video/mov"
		case "3gp4", "3gp5", "3gp6", "3gp7":
			return "video/3gpp"
		case "heic", "heix", "mif1", "msf1", "avif", "avis":
			return ""
		default:
			return "video/mp4"
		}
	}
	if len(b) >= 4 && b[0] == 0xff && b[1]&0xe0 == 0xe0 {
		// ADTS 的 layer 为 00，MP3 为 01，排除保留的版本、码率和采样率。
		if b[1]&0xf6 == 0xf0 && (b[2]>>2)&15 < 13 {
			return "audio/aac"
		}
		if b[1]&6 == 2 && b[1]&0x18 != 8 && b[2]>>4 != 15 && b[2]&12 != 12 {
			return provider.AudioMP3
		}
	}
	switch {
	case bytes.HasPrefix(b, []byte("fLaC")):
		return "audio/flac"
	case bytes.HasPrefix(b, []byte("FLV\x01")):
		return "video/x-flv"
	case bytes.HasPrefix(b, []byte("\x00\x00\x01\xba")), bytes.HasPrefix(b, []byte("\x00\x00\x01\xb3")):
		return "video/mpeg"
	case bytes.HasPrefix(b, []byte("\x30\x26\xb2\x75\x8e\x66\xcf\x11\xa6\xd9\x00\xaa\x00\x62\xce\x6c")):
		return "video/wmv"
	}
	mime := http.DetectContentType(b)
	switch mime {
	case "audio/wave":
		return provider.AudioWAV
	case "application/ogg":
		if bytes.Contains(b, []byte("\x80theora")) {
			return ""
		}
		return "audio/ogg"
	case "video/webm":
		// WebM 的 CodecID 区分纯音频与带音轨的视频。
		video := bytes.Contains(b, []byte("\x86\x85V_VP")) || bytes.Contains(b, []byte("\x86\x85V_AV1"))
		audio := bytes.Contains(b, []byte("\x86\x86A_OPUS")) || bytes.Contains(b, []byte("\x86\x88A_VORBIS"))
		if audio && !video {
			return "audio/webm"
		}
		return mime
	case provider.AudioMP3, "audio/aiff", "video/avi", provider.PDF:
		return mime
	}
	return ""
}
