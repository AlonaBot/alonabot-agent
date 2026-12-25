package memory

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"io"
	"iter"
	"slices"

	"golang.org/x/image/draw"
)

const (
	gifMaxBytes         = 32 << 20
	gifMaxCanvasPixels  = 16_777_216
	gifMaxDecodedPixels = 64 << 20
	// 每帧 32×32 格，每格 4 个 uint32 通道和，共 16 KiB。1024 帧把缩略图限制在 16 MiB。
	gifThumbnailSide    = 32
	gifMaxFrames        = 1024
	gifMaxOutputSide    = 1024
	gifMaxKeyframes     = 9
	gifUniformFrames    = 4
	gifSmallGridColumns = 2
	gifGridColumns      = 3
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

// gifPNG 预检 GIF 资源用量，逐帧合成后将最多九个有序关键帧编码为单张 PNG。
func gifPNG(content []byte) ([]byte, string, error) {
	// 1. 完整解码前限制画布、帧数及累计像素，防止压缩内容放大内存占用。
	if len(content) > gifMaxBytes {
		return nil, "", fmt.Errorf("gif input exceeds %d bytes", gifMaxBytes)
	}
	configuration, err := gif.DecodeConfig(bytes.NewReader(content))
	if err != nil {
		return nil, "", fmt.Errorf("decode gif configuration: %w", err)
	}
	if configuration.Width <= 0 || configuration.Height <= 0 || int64(configuration.Width)*int64(configuration.Height) > gifMaxCanvasPixels {
		return nil, "", fmt.Errorf("gif canvas %dx%d exceeds the positive %d-pixel limit", configuration.Width, configuration.Height, gifMaxCanvasPixels)
	}
	prefix, total, err := inspectGIF(content, configuration)
	if err != nil {
		return nil, "", fmt.Errorf("inspect gif frames: %w", err)
	}
	animation, err := gif.DecodeAll(prefix)
	if err != nil {
		return nil, "", fmt.Errorf("decode gif frames: %w", err)
	}

	// 2. 短动图直接绘制全部帧。长动图先用缩略图选帧，再复用画布重放。
	canvas := image.NewRGBA(image.Rect(0, 0, configuration.Width, configuration.Height))
	var previous *image.RGBA
	for index, disposal := range animation.Disposal {
		if disposal > gif.DisposalPrevious {
			return nil, "", fmt.Errorf("unsupported gif disposal %d in frame %d", disposal, index)
		}
		if disposal == gif.DisposalPrevious && previous == nil {
			previous = image.NewRGBA(canvas.Bounds())
		}
	}
	screens := gifScreens(animation, canvas, previous)
	var selected []int
	if len(animation.Image) <= gifMaxKeyframes {
		for index := range animation.Image {
			selected = append(selected, index)
		}
	} else {
		thumbnails := make([]gifThumbnail, len(animation.Image))
		var thumbnail gifThumbnail
		for index, disposed := range screens {
			drawn := animation.Image[index].Bounds()
			if !disposed.In(drawn) {
				thumbnail.update(canvas, disposed)
			}
			thumbnail.update(canvas, drawn)
			thumbnails[index] = thumbnail
		}
		selected = gifKeyframes(thumbnails)
	}

	// 3. 按时间顺序排版，单格省去边框。
	columns, gap := 1, 0
	if len(selected) > 1 {
		columns, gap = gifSmallGridColumns, gifGridGap
	}
	if len(selected) > gifSmallGridColumns*gifSmallGridColumns {
		columns = gifGridColumns
	}
	rows := (len(selected) + columns - 1) / columns
	width, height := fitGIF(configuration.Width, configuration.Height, (gifMaxOutputSide-(columns+1)*gap)/columns, (gifMaxOutputSide-(rows+1)*gap)/rows)
	sheet := image.NewRGBA(image.Rect(0, 0, columns*width+(columns+1)*gap, rows*height+(rows+1)*gap))
	if gap > 0 {
		draw.Draw(sheet, sheet.Bounds(), image.NewUniform(color.Gray{Y: 128}), image.Point{}, draw.Src)
	}
	cell := 0
	for index := range screens {
		if index != selected[cell] {
			continue
		}

		origin := image.Pt(gap+(cell%columns)*(width+gap), gap+(cell/columns)*(height+gap))
		bounds := image.Rectangle{Min: origin, Max: origin.Add(image.Pt(width, height))}
		draw.ApproxBiLinear.Scale(sheet, bounds, canvas, canvas.Bounds(), draw.Src, nil)
		cell++
		if cell == len(selected) {
			break
		}
	}

	// 4. 图例区分原始总帧数和实际解码范围。
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, sheet); err != nil {
		return nil, "", fmt.Errorf("encode gif contact sheet: %w", err)
	}
	var legend string
	if total > 1 {
		var partial string
		if len(animation.Image) < total {
			partial = fmt.Sprintf(", first %d frames only", len(animation.Image))
		}
		legend = fmt.Sprintf("Animated GIF (%d frames%s) with keyframes in time order, left to right then top to bottom.", total, partial)
	}
	return encoded.Bytes(), legend, nil
}

// gifScreens 在处置前交出合成画布，同时返回上一帧处置影响的区域。每次遍历从背景重新开始。
func gifScreens(animation *gif.GIF, canvas, previous *image.RGBA) iter.Seq2[int, image.Rectangle] {
	return func(yield func(int, image.Rectangle) bool) {
		changed := canvas.Bounds()
		draw.Draw(canvas, changed, image.NewUniform(gifBackground(animation, animation.Image[0])), image.Point{}, draw.Src)
		for index, frame := range animation.Image {
			bounds := frame.Bounds()
			disposal := animation.Disposal[index]
			if disposal == gif.DisposalPrevious {
				draw.Draw(previous, bounds, canvas, bounds.Min, draw.Src)
			}
			draw.Draw(canvas, bounds, frame, bounds.Min, draw.Over)
			if !yield(index, changed) {
				return
			}
			changed = bounds
			switch disposal {
			case gif.DisposalBackground:
				draw.Draw(canvas, bounds, image.NewUniform(gifBackground(animation, frame)), image.Point{}, draw.Src)
			case gif.DisposalPrevious:
				draw.Draw(canvas, bounds, previous, bounds.Min, draw.Src)
			default:
				changed = image.Rectangle{}
			}
		}
	}
}

// gifThumbnail 按区域累加预乘色和透明度，保留细笔画对画面差异的贡献。
type gifThumbnail [gifThumbnailSide * gifThumbnailSide][4]uint32

// update 只重算变化覆盖的格子，避免小帧反复扫描大画布。
func (t *gifThumbnail) update(canvas *image.RGBA, changed image.Rectangle) {
	w := (canvas.Rect.Dx() + gifThumbnailSide - 1) / gifThumbnailSide
	h := (canvas.Rect.Dy() + gifThumbnailSide - 1) / gifThumbnailSide
	for y := changed.Min.Y / h * h; y < changed.Max.Y; y += h {
		for x := changed.Min.X / w * w; x < changed.Max.X; x += w {
			var sum [4]uint32
			for row := y; row < min(y+h, canvas.Rect.Max.Y); row++ {
				offset := canvas.PixOffset(x, row)
				pixels := canvas.Pix[offset : offset+4*min(w, canvas.Rect.Max.X-x)]
				for len(pixels) >= 4 {
					sum[0] += uint32(pixels[0])
					sum[1] += uint32(pixels[1])
					sum[2] += uint32(pixels[2])
					sum[3] += uint32(pixels[3])
					pixels = pixels[4:]
				}
			}
			t[y/h*gifThumbnailSide+x/w] = sum
		}
	}
}

// gifKeyframes 为长动图保留四个均匀位置的不同画面，再用距离已选画面最远的帧补齐。
func gifKeyframes(frames []gifThumbnail) []int {
	selected := make([]int, 0, gifMaxKeyframes)
	nearest := make([]int64, len(frames))
	best := 0
	for position := 0; ; position++ {
		next := best
		if position < gifUniformFrames {
			next = position * (len(frames) - 1) / (gifUniformFrames - 1)
			if position > 0 && nearest[next] == 0 {
				continue
			}
		}
		selected = append(selected, next)
		if len(selected) == gifMaxKeyframes {
			break
		}
		last := &frames[next]
		best = 0
		for i := range frames {
			var distance int64
			for cell, channels := range last {
				for channel, value := range channels {
					other := frames[i][cell][channel]
					distance += int64(max(value, other) - min(value, other))
				}
			}
			if len(selected) == 1 || distance < nearest[i] {
				nearest[i] = distance
			}
			if nearest[i] > nearest[best] {
				best = i
			}
		}
		if nearest[best] == 0 {
			break
		}
	}
	slices.Sort(selected)
	return selected
}

// inspectGIF 遍历所有块统计总帧数并检查结构，只把预算内的完整前缀交给解码器。
func inspectGIF(content []byte, configuration image.Config) (io.Reader, int, error) {
	reader := bytes.NewReader(content[gifHeaderSize:])
	if err := skipGIFPalette(reader, content[10]); err != nil {
		return nil, 0, err
	}
	frames, end := 0, 0
	var pixels int64
	for {
		start := len(content) - reader.Len()
		block, err := reader.ReadByte()
		if err != nil {
			return nil, 0, fmt.Errorf("read gif block: %w", err)
		}
		switch block {
		case gifTrailer:
			if frames == 0 {
				return nil, 0, fmt.Errorf("gif contains no image frames")
			}
			if end > 0 {
				return io.MultiReader(bytes.NewReader(content[:end]), bytes.NewReader([]byte{gifTrailer})), frames, nil
			}
			return bytes.NewReader(content), frames, nil
		case gifExtensionBlock:
			if _, err := reader.ReadByte(); err != nil {
				return nil, 0, fmt.Errorf("read gif extension label: %w", err)
			}
		case gifImageBlock:
			var descriptor [gifDescriptorSize]byte
			if _, err := io.ReadFull(reader, descriptor[:]); err != nil {
				return nil, 0, fmt.Errorf("read gif image descriptor: %w", err)
			}
			left := int(binary.LittleEndian.Uint16(descriptor[0:2]))
			top := int(binary.LittleEndian.Uint16(descriptor[2:4]))
			width := int(binary.LittleEndian.Uint16(descriptor[4:6]))
			height := int(binary.LittleEndian.Uint16(descriptor[6:8]))
			if width == 0 || height == 0 || left+width > configuration.Width || top+height > configuration.Height {
				return nil, 0, fmt.Errorf("gif frame rectangle (%d,%d)-(%d,%d) is outside canvas %dx%d", left, top, left+width, top+height, configuration.Width, configuration.Height)
			}
			frames++
			pixels += int64(width) * int64(height)
			if end == 0 && (frames > gifMaxFrames || pixels > gifMaxDecodedPixels) {
				end = start
			}
			if err := skipGIFPalette(reader, descriptor[8]); err != nil {
				return nil, 0, err
			}
			if _, err := reader.ReadByte(); err != nil {
				return nil, 0, fmt.Errorf("read gif lzw code size: %w", err)
			}
		default:
			return nil, 0, fmt.Errorf("invalid gif block 0x%02x", block)
		}
		if err := skipGIFBlocks(reader); err != nil {
			return nil, 0, err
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
