package memory

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"

	componentapi "github.com/AlonaBot/AlonaBot/sdk/component"
	mediaapi "github.com/AlonaBot/AlonaBot/sdk/media"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// ImagePlaceholder 标记未向当前模型提供原图的位置。
const ImagePlaceholder = "[image]"

// ReadImage 读取并识别入站图片，将 GIF 合成为单张 PNG；读取或转换失败时返回原因。
func (a *Store) ReadImage(ctx context.Context, source message.MediaSource) (provider.Image, error) {
	incoming := source.Incoming
	if incoming == nil {
		return provider.Image{}, fmt.Errorf("image source has no incoming media")
	}

	if incoming.Readability != message.Readable {
		return provider.Image{}, fmt.Errorf("image is not readable: %d", incoming.Readability)
	}
	return a.ReadTokenImage(ctx, source, incoming.MIME)
}

// ReadTokenImage 读取已授权的媒体，统一规范化入站和插件图片。
func (*Store) ReadTokenImage(ctx context.Context, source message.MediaSource, declared string) (provider.Image, error) {
	reader, err := mediaapi.Open(ctx, source)
	if err != nil {
		return provider.Image{}, err
	}
	content, err := readImageBytes(reader)
	if err != nil {
		return provider.Image{}, err
	}
	return decodeImage(content, declared)
}

// ReadImageFile 读取 Core 主机上的图片，相对路径以 Shell 的工作目录为准。
func ReadImageFile(ctx context.Context, path string) (provider.Image, error) {
	if !filepath.IsAbs(path) {
		path = filepath.Join(workspaceDir(componentapi.DataDir(ctx)), path)
	}
	reader, err := os.Open(path)
	if err != nil {
		return provider.Image{}, fmt.Errorf("read image file: %w", err)
	}
	content, err := readImageBytes(reader)
	if err != nil {
		return provider.Image{}, fmt.Errorf("read image file: %w", err)
	}
	return decodeImage(content, "")
}

// readImageBytes 接管图片流，合并读取和关闭错误。
func readImageBytes(reader io.ReadCloser) ([]byte, error) {
	content, err := io.ReadAll(reader)
	return content, errors.Join(err, reader.Close())
}

// decodeImage 识别图片类型并规范化内容，空内容和不支持的类型返回错误。
func decodeImage(content []byte, declared string) (provider.Image, error) {
	if len(content) == 0 {
		return provider.Image{}, fmt.Errorf("image is empty")
	}

	// 1. 规范化声明，优先采用可识别的字节头，修正缺失或误报的 MIME。
	mediaType, _, parseError := mime.ParseMediaType(declared)
	if detected := http.DetectContentType(content); supportedImageMIME(detected) {
		mediaType = detected
	} else if declared != "" && parseError != nil {
		return provider.Image{}, fmt.Errorf("parse image MIME %q: %w", declared, parseError)
	}
	if !supportedImageMIME(mediaType) {
		return provider.Image{}, fmt.Errorf("unsupported image MIME: %q", declared)
	}

	// 2. 每张 GIF 转换为一张 PNG，保持图片编号与附件路径的一一对应。
	return normalizeImage(mediaType, content)
}

// normalizeImage 将 GIF 转换为 PNG，其余已支持的格式保留原始字节。
func normalizeImage(mediaType string, content []byte) (provider.Image, error) {
	if mediaType == provider.ImageGIF {
		converted, legend, err := gifPNG(content)
		if err != nil {
			return provider.Image{}, fmt.Errorf("convert gif image: %w", err)
		}
		return provider.Image{MediaType: provider.ImagePNG, Data: converted, Legend: legend}, nil
	}
	return provider.Image{MediaType: mediaType, Data: content}, nil
}

// supportedImageMIME 接受当前 Provider 支持的 JPEG、PNG、GIF 和 WebP 媒体类别。
func supportedImageMIME(mime string) bool {
	switch mime {
	case provider.ImageJPEG, provider.ImagePNG, provider.ImageGIF, provider.ImageWebP:
		return true
	default:
		return false
	}
}
