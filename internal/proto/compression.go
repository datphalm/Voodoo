package proto

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
)

func codec(name string, b []byte) string {
	name = strings.ToLower(strings.TrimSpace(name))
	switch name {
	case "", "identity":
		return "identity"
	case "auto", "deflate":
		if len(b) >= 2 && b[0]&0x0f == 8 && b[0]>>4 <= 7 && binary.BigEndian.Uint16(b)%31 == 0 {
			return "zlib"
		}
		if name == "deflate" {
			return "raw-deflate"
		}
		if len(b) >= 2 && b[0] == 0x1f && b[1] == 0x8b {
			return "gzip"
		}
		return "identity"
	}
	return name
}

func Unwrap(encoding string, data []byte) ([]byte, error) {
	if len(data) > MaxBytes {
		return nil, errLimit
	}
	body, _, err := openFrame(encoding, data)
	return body, err
}

func openFrame(encoding string, data []byte) ([]byte, string, error) {
	mode := codec(encoding, data)
	body, err := unwrap(mode, data)
	// A raw protobuf varint such as 08 1d can also look like a zlib header.
	if err != nil && err != errLimit && mode == "zlib" {
		switch strings.ToLower(strings.TrimSpace(encoding)) {
		case "auto":
			return data, "identity", nil
		case "deflate":
			mode = "raw-deflate"
			body, err = unwrap(mode, data)
		}
	}
	return body, mode, err
}

func unwrap(encoding string, data []byte) ([]byte, error) {
	if encoding == "identity" {
		return data, nil
	}
	if encoding == "permessage-deflate" {
		// RFC 7692 removes the sync-flush suffix. A final empty block gives
		// Go's inflater an explicit end-of-stream after the restored suffix.
		data = append(bytes.Clone(data), 0, 0, 0xff, 0xff, 1, 0, 0, 0xff, 0xff)
	}
	src := bytes.NewReader(data)
	var reader io.ReadCloser
	var err error
	switch encoding {
	case "gzip":
		reader, err = gzip.NewReader(src)
	case "zlib":
		reader, err = zlib.NewReader(src)
	case "raw-deflate", "permessage-deflate":
		reader = flate.NewReader(src)
	default:
		return nil, fmt.Errorf("unsupported content encoding %q", encoding)
	}
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	plain, err := io.ReadAll(io.LimitReader(reader, MaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(plain) > MaxBytes {
		return nil, errLimit
	}
	if src.Len() != 0 {
		return nil, errors.New("trailing compressed data")
	}
	return plain, nil
}

func Wrap(encoding string, data []byte) ([]byte, error) {
	if len(data) > MaxBytes {
		return nil, errLimit
	}
	encoding = strings.ToLower(strings.TrimSpace(encoding))
	var buf bytes.Buffer
	var writer io.WriteCloser
	switch encoding {
	case "", "identity", "auto":
		return data, nil
	case "gzip":
		writer = gzip.NewWriter(&buf)
	case "deflate", "zlib":
		writer = zlib.NewWriter(&buf)
	case "raw-deflate", "permessage-deflate":
		w, err := flate.NewWriter(&buf, flate.DefaultCompression)
		if err != nil {
			return nil, err
		}
		writer = w
		if encoding == "permessage-deflate" {
			defer w.Close()
			if _, err = w.Write(data); err != nil {
				return nil, err
			}
			if err = w.Flush(); err != nil {
				return nil, err
			}
			if buf.Len()-4 > MaxBytes {
				return nil, errLimit
			}
			return buf.Bytes()[:buf.Len()-4], nil
		}
	default:
		return nil, fmt.Errorf("unsupported content encoding %q", encoding)
	}
	if _, err := writer.Write(data); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	if buf.Len() > MaxBytes {
		return nil, errLimit
	}
	return buf.Bytes(), nil
}
