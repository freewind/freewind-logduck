package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const imageCompressTimeout = 30 * time.Second

// compressImage 用 ffmpeg 按等比将图片长宽均限制在 maxImageDim 以内，并转为有损 WebP。
func compressImage(ctx context.Context, data []byte, srcMIME string) ([]byte, string, error) {
	ext, ok := allowedImageExts[srcMIME]
	if !ok {
		return nil, "", invalidInputf("unsupported image type %q", srcMIME)
	}
	tmpDir, err := os.MkdirTemp("", "logduck-img-*")
	if err != nil {
		return nil, "", fmt.Errorf("create temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	inPath := filepath.Join(tmpDir, "input"+ext)
	outPath := filepath.Join(tmpDir, "output.webp")
	if err := os.WriteFile(inPath, data, 0o600); err != nil {
		return nil, "", fmt.Errorf("write temp input: %w", err)
	}

	vf := fmt.Sprintf("scale='min(%d,iw)':'min(%d,ih)':force_original_aspect_ratio=decrease:flags=lanczos,setsar=1", maxImageDim, maxImageDim)
	args := []string{
		"-v", "error",
		"-y",
		"-i", inPath,
		"-an", "-sn", "-dn",
		"-map_metadata", "-1",
		"-vf", vf,
	}
	if srcMIME == "image/gif" {
		args = append(args, "-c:v", "libwebp_anim", "-lossless", "0", "-q:v", strconv.Itoa(imageWebPQuality), "-loop", "0")
	} else {
		args = append(args, "-c:v", "libwebp", "-lossless", "0", "-q:v", strconv.Itoa(imageWebPQuality), "-frames:v", "1")
	}
	args = append(args, outPath)

	execCtx, cancel := context.WithTimeout(ctx, imageCompressTimeout)
	defer cancel()
	var stderr bytes.Buffer
	cmd := exec.CommandContext(execCtx, "ffmpeg", args...)
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return nil, "", fmt.Errorf("ffmpeg compress failed: %w (%s)", err, msg)
		}
		return nil, "", fmt.Errorf("ffmpeg compress failed: %w", err)
	}

	out, err := os.ReadFile(outPath)
	if err != nil {
		return nil, "", fmt.Errorf("read compressed image: %w", err)
	}
	if len(out) == 0 {
		return nil, "", fmt.Errorf("compressed image is empty")
	}
	return out, "image/webp", nil
}
