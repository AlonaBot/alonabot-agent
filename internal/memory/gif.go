package memory

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"image/png"
	"io"
)

const (
	gifMaxBytes         = 32 << 20
	gifMaxCanvasPixels  = 16_777_216
	gifMaxDecodedPixels = 64 << 20
	gifMaxFrames        = 256
	gifMaxOutputSide    = 1024
	gifMaxKeyframes     = 4
	gifGridColumns      = 2
	gifGridGap          = 2
	gifHeaderSize       = 13
	gifDescriptorSize   = 9
	gifColorTableFlag   = 0x80
	gifColorTableMask   = 0x07
	gifColorBytes       = 3
	gifExtensionBlock   = 0x21
	gifImageBlock       = 0x2c
	gifTrailer          = 0x3b
)

// gifPNG 预检 GIF 资源用量，逐帧合成后将最多四个有序关键帧编码为单张 PNG。
func gifPNG(content []byte) ([]byte, error) {
	// 1. 完整解码前限制画布、帧数及累计像素，防止压缩内容放大内存占用。
	if len(content) > gifMaxBytes {
		return nil, fmt.Errorf("gif input exceeds %d bytes", gifMaxBytes)
	}
	configuration, err := gif.DecodeConfig(bytes.NewReader(content))
	if err != nil {
		return nil, fmt.Errorf("decode gif configuration: %w", err)
	}
	if configuration.Width <= 0 || configuration.Height <= 0 || int64(configuration.Width)*int64(configuration.Height) > gifMaxCanvasPixels {
		return nil, fmt.Errorf("gif canvas %dx%d exceeds the positive %d-pixel limit", configuration.Width, configuration.Height, gifMaxCanvasPixels)
	}
	if err := inspectGIF(content, configuration); err != nil {
		return nil, fmt.Errorf("inspect gif frames: %w", err)
	}
	animation, err := gif.DecodeAll(bytes.NewReader(content))
	if err != nil {
		return nil, fmt.Errorf("decode gif frames: %w", err)
	}

	// 2. 计算单图或网格尺寸，保留原始宽高比和从左到右、从上到下的时间顺序。
	count := min(len(animation.Image), gifMaxKeyframes)
	columns, rows, gap := 1, 1, 0
	if count > 1 {
		columns, rows, gap = gifGridColumns, (count+1)/gifGridColumns, gifGridGap
	}
	width, height := fitGIF(configuration.Width, configuration.Height, (gifMaxOutputSide-(columns+1)*gap)/columns, (gifMaxOutputSide-(rows+1)*gap)/rows)
	sheet := image.NewRGBA(image.Rect(0, 0, columns*width+(columns+1)*gap, rows*height+(rows+1)*gap))
	if gap > 0 {
		draw.Draw(sheet, sheet.Bounds(), image.NewUniform(color.Gray{Y: 128}), image.Point{}, draw.Src)
	}
	canvas := image.NewRGBA(image.Rect(0, 0, configuration.Width, configuration.Height))
	draw.Draw(canvas, canvas.Bounds(), image.NewUniform(gifBackground(animation, animation.Image[0])), image.Point{}, draw.Src)

	// 3. 每帧先保存 Previous 状态，绘制并采样，再执行该帧的处置，未采样帧同样参与合成。
	next := 0
	var previous *image.RGBA
	for index, frame := range animation.Image {
		disposal := animation.Disposal[index]
		if disposal > gif.DisposalPrevious {
			return nil, fmt.Errorf("unsupported gif disposal %d in frame %d", disposal, index)
		}
		if disposal == gif.DisposalPrevious {
			if previous == nil {
				previous = image.NewRGBA(canvas.Bounds())
			}
			draw.Draw(previous, frame.Bounds(), canvas, frame.Bounds().Min, draw.Src)
		}
		draw.Draw(canvas, frame.Bounds(), frame, frame.Bounds().Min, draw.Over)
		selected := 0
		if count > 1 {
			selected = next * (len(animation.Image) - 1) / (count - 1)
		}
		if next < count && index == selected {
			origin := image.Pt(gap+(next%columns)*(width+gap), gap+(next/columns)*(height+gap))
			scaleGIF(sheet, image.Rectangle{Min: origin, Max: origin.Add(image.Pt(width, height))}, canvas)
			next++
		}
		switch disposal {
		case gif.DisposalBackground:
			draw.Draw(canvas, frame.Bounds(), image.NewUniform(gifBackground(animation, frame)), image.Point{}, draw.Src)
		case gif.DisposalPrevious:
			draw.Draw(canvas, frame.Bounds(), previous, frame.Bounds().Min, draw.Src)
		}
	}

	// 4. 输出与普通 PNG 共用模型请求和持久化路径。
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, sheet); err != nil {
		return nil, fmt.Errorf("encode gif contact sheet: %w", err)
	}
	return encoded.Bytes(), nil
}

// inspectGIF 遍历块头并预检帧数量及累计像素；压缩子块只跳过，不分配解压后的帧。
func inspectGIF(content []byte, configuration image.Config) error {
	reader := bytes.NewReader(content[gifHeaderSize:])
	if err := skipGIFPalette(reader, content[10]); err != nil {
		return err
	}
	frames := 0
	var pixels int64
	for {
		block, err := reader.ReadByte()
		if err != nil {
			return fmt.Errorf("read gif block: %w", err)
		}
		switch block {
		case gifTrailer:
			if frames == 0 {
				return fmt.Errorf("gif contains no image frames")
			}
			return nil
		case gifExtensionBlock:
			if _, err := reader.ReadByte(); err != nil {
				return fmt.Errorf("read gif extension label: %w", err)
			}
		case gifImageBlock:
			var descriptor [gifDescriptorSize]byte
			if _, err := io.ReadFull(reader, descriptor[:]); err != nil {
				return fmt.Errorf("read gif image descriptor: %w", err)
			}
			left := int(binary.LittleEndian.Uint16(descriptor[0:2]))
			top := int(binary.LittleEndian.Uint16(descriptor[2:4]))
			width := int(binary.LittleEndian.Uint16(descriptor[4:6]))
			height := int(binary.LittleEndian.Uint16(descriptor[6:8]))
			if width == 0 || height == 0 || left+width > configuration.Width || top+height > configuration.Height {
				return fmt.Errorf("gif frame rectangle (%d,%d)-(%d,%d) is outside canvas %dx%d", left, top, left+width, top+height, configuration.Width, configuration.Height)
			}
			frames++
			pixels += int64(width) * int64(height)
			if frames > gifMaxFrames || pixels > gifMaxDecodedPixels {
				return fmt.Errorf("gif exceeds frame limits: %d frames (maximum %d), %d decoded pixels (maximum %d)", frames, gifMaxFrames, pixels, gifMaxDecodedPixels)
			}
			if err := skipGIFPalette(reader, descriptor[8]); err != nil {
				return err
			}
			if _, err := reader.ReadByte(); err != nil {
				return fmt.Errorf("read gif lzw code size: %w", err)
			}
		default:
			return fmt.Errorf("invalid gif block 0x%02x", block)
		}
		if err := skipGIFBlocks(reader); err != nil {
			return err
		}
	}
}

// skipGIFPalette 跳过块头声明的全局或局部调色板，截断时保留读取原因。
func skipGIFPalette(reader *bytes.Reader, flags byte) error {
	if flags&gifColorTableFlag == 0 {
		return nil
	}
	size := gifColorBytes * (1 << ((flags & gifColorTableMask) + 1))
	if _, err := io.CopyN(io.Discard, reader, int64(size)); err != nil {
		return fmt.Errorf("read gif color table: %w", err)
	}
	return nil
}

// skipGIFBlocks 跳过以零长度终止的子块，截断时返回原始读取原因。
func skipGIFBlocks(reader *bytes.Reader) error {
	for {
		size, err := reader.ReadByte()
		if err != nil {
			return fmt.Errorf("read gif sub-block size: %w", err)
		}
		if size == 0 {
			return nil
		}
		if _, err := io.CopyN(io.Discard, reader, int64(size)); err != nil {
			return fmt.Errorf("read gif sub-block: %w", err)
		}
	}
}

// gifBackground 对透明帧恢复透明背景，其余帧采用全局调色板的背景色。
func gifBackground(animation *gif.GIF, frame *image.Paletted) color.Color {
	for _, shade := range frame.Palette {
		if _, _, _, alpha := shade.RGBA(); alpha == 0 {
			return color.Transparent
		}
	}
	if palette, ok := animation.Config.ColorModel.(color.Palette); ok && int(animation.BackgroundIndex) < len(palette) {
		return palette[animation.BackgroundIndex]
	}
	// 无全局调色板时，GIF 未定义背景色，画布保持透明。
	return color.Transparent
}

// fitGIF 将画布等比缩小到目标矩形内，保持至少一个像素且不放大。
func fitGIF(width, height, maxWidth, maxHeight int) (int, int) {
	if width <= maxWidth && height <= maxHeight {
		return width, height
	}
	if int64(width)*int64(maxHeight) > int64(height)*int64(maxWidth) {
		return maxWidth, max(1, height*maxWidth/width)
	}
	return max(1, width*maxHeight/height), maxHeight
}

// scaleGIF 用最近邻采样将完整合成画布写入拼图目标区域，保留透明像素。
func scaleGIF(target *image.RGBA, bounds image.Rectangle, canvas *image.RGBA) {
	for y := range bounds.Dy() {
		for x := range bounds.Dx() {
			target.SetRGBA(bounds.Min.X+x, bounds.Min.Y+y, canvas.RGBAAt(x*canvas.Bounds().Dx()/bounds.Dx(), y*canvas.Bounds().Dy()/bounds.Dy()))
		}
	}
}
