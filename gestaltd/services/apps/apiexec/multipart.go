package apiexec

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"mime/multipart"
	"net/textproto"
	"sort"
	"strings"
)

const MaxMultipartFileBytes = 20 << 20

var ErrInvalidMultipart = errors.New("invalid multipart upload")

func EncodeMultipart(params map[string]any) ([]byte, string, error) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	names := make([]string, 0, len(params))
	for name := range params {
		names = append(names, name)
	}
	sort.Strings(names)
	totalBytes := 0
	for _, name := range names {
		if name == "" || strings.ContainsAny(name, "\r\n") {
			return nil, "", fmt.Errorf("%w: invalid field name", ErrInvalidMultipart)
		}
		value := params[name]
		if file, ok := value.(map[string]any); ok {
			filename, _ := file["filename"].(string)
			encoded, encodedOK := file["content_base64"].(string)
			contentType, _ := file["content_type"].(string)
			if filename == "" || strings.ContainsAny(filename, "\r\n") || !encodedOK {
				return nil, "", fmt.Errorf("%w: %s needs filename and content_base64", ErrInvalidMultipart, name)
			}
			if len(encoded) > base64.StdEncoding.EncodedLen(MaxMultipartFileBytes-totalBytes) {
				return nil, "", fmt.Errorf("%w: files exceed 20 MiB", ErrInvalidMultipart)
			}
			data, err := base64.StdEncoding.Strict().DecodeString(encoded)
			if err != nil || len(data) > MaxMultipartFileBytes-totalBytes {
				return nil, "", fmt.Errorf("%w: invalid or oversized content_base64", ErrInvalidMultipart)
			}
			totalBytes += len(data)
			if contentType == "" {
				contentType = "application/octet-stream"
			}
			if _, _, err := mime.ParseMediaType(contentType); err != nil || strings.ContainsAny(contentType, "\r\n") {
				return nil, "", fmt.Errorf("%w: invalid content_type", ErrInvalidMultipart)
			}
			header := make(textproto.MIMEHeader)
			header.Set("Content-Disposition", mime.FormatMediaType("form-data", map[string]string{"name": name, "filename": filename}))
			header.Set("Content-Type", contentType)
			part, err := writer.CreatePart(header)
			if err != nil {
				return nil, "", err
			}
			if _, err := part.Write(data); err != nil {
				return nil, "", err
			}
			continue
		}
		var text string
		switch v := value.(type) {
		case string:
			text = v
		case bool, float64, int, int64, json.Number:
			text = fmt.Sprint(v)
		default:
			return nil, "", fmt.Errorf("%w: unsupported field %s", ErrInvalidMultipart, name)
		}
		if err := writer.WriteField(name, text); err != nil {
			return nil, "", err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, "", err
	}
	return body.Bytes(), writer.FormDataContentType(), nil
}
