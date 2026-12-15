package main

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	kit "voodoo/drivers/internal/driverkit"
)

type previewState struct {
	fragment []byte
	wire     bool
}

// The clean preview creates its own graphics pipeline for each draw.
// Only its private layer knows about substitutions. No disk edits or
// per-machine layer registration are needed.
type previewLayer struct {
	request, response *os.File
	frames            uint32
	states            []previewState
}

func (p *previewLayer) close() error {
	if p == nil || p.request == nil {
		return nil
	}
	err := errors.Join(p.request.Close(), p.response.Close())
	p.request, p.response = nil, nil
	return err
}

func (p *previewLayer) exchange(packet []byte) error {
	if _, err := p.request.Write(packet); err != nil {
		return err
	}
	var ack [8]byte
	if _, err := io.ReadFull(p.response, ack[:]); err != nil {
		return err
	}
	if binary.LittleEndian.Uint32(ack[:4]) != p.frames || binary.LittleEndian.Uint32(ack[4:]) != 1 {
		return errors.New("Vulkan layer did not bind the requested graphics pipeline")
	}
	return nil
}

func (p *previewLayer) draw(c *kit.Child, line string) (object, error) {
	if p.request == nil {
		return nil, io.ErrClosedPipe
	}
	stack := p.states
	state := stack[len(stack)-1]
	switch {
	case line == "status":
	case line == "undo" && len(stack) > 1:
		// Drop the popped fragment as soon as the draw commits.
		stack = stack[:len(stack)-1]
		state = stack[len(stack)-1]
	case line == "wire 0" || line == "wire 1":
		state.wire = line == "wire 1"
		stack = append(stack, state)
	case strings.HasPrefix(line, "shader "):
		spv, err := hex.DecodeString(strings.TrimPrefix(line, "shader "))
		if err != nil || len(spv) < 20 || len(spv) > 128<<10 || len(spv)%4 != 0 {
			return nil, errors.New("invalid preview SPIR-V")
		}
		state.fragment = spv
		stack = append(stack, state)
	default:
		return nil, errors.New("invalid preview operation")
	}
	p.frames++
	packet := make([]byte, 12+len(state.fragment))
	binary.LittleEndian.PutUint32(packet, p.frames)
	binary.LittleEndian.PutUint32(packet[4:], uint32(len(state.fragment)))
	if state.wire {
		packet[8] = 1
	}
	copy(packet[12:], state.fragment)
	// A write larger than the pipe buffer needs the application to be
	// drawing concurrently. The acknowledgement is sent from vkCmdBindPipeline.
	done := make(chan error, 1)
	go func() { done <- p.exchange(packet) }()
	frame, err := c.Call("draw")
	select {
	case result := <-done:
		err = errors.Join(err, result)
	case <-time.After(time.Second):
		err = errors.Join(err, errors.New("no response from private Vulkan layer"), c.Close(), <-done)
	}
	if err != nil {
		return nil, errors.Join(err, c.Close(), p.close())
	}
	pixel, ok := frame["pixel"].([]any)
	if !ok || len(pixel) != 4 {
		return nil, errors.Join(errors.New("missing RGBA readback"), c.Close(), p.close())
	}
	if len(stack) < len(p.states) {
		clear(p.states[len(stack):])
	}
	p.states = stack
	// A fresh pipeline is created for every frame. Use the reversible
	// input identity, never a transient Vulkan handle, across draws.
	digest := sha256.Sum256(state.fragment)
	shader := hex.EncodeToString(digest[:])
	if state.fragment == nil {
		shader = "original"
	}
	return object{"pid": float64(c.PID()), "pixel": pixel, "wireframe": state.wire,
		"depth": len(stack) - 1, "frames": p.frames, "shaderId": shader,
		"pipelineId": fmt.Sprintf("%s/%t", shader, state.wire), "layer": "VK_LAYER_VOODOO_live",
		"pipelineBinds": p.frames, "external": true}, nil
}
