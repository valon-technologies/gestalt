package server

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/valon-technologies/gestalt/server/services/apps/apiexec"
)

var errMultipartTooLarge = errors.New("multipart upload exceeds size limit")

func readOperationMultipart(w http.ResponseWriter, r *http.Request) (map[string]any, error) {
	// Only authenticated, catalog-declared upload operations may exceed the JSON limit.
	if body, ok := r.Context().Value(requestBodyContextKey).(io.ReadCloser); ok {
		r.Body = http.MaxBytesReader(w, body, apiexec.MaxMultipartFileBytes+(1<<20))
	}
	defer func() { _ = r.Body.Close() }()
	reader, err := r.MultipartReader()
	if err != nil {
		return nil, err
	}
	params := make(map[string]any)
	fileBytes := 0
	fieldBytes := 0
	for count := 0; ; count++ {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			return params, nil
		}
		if err != nil {
			return nil, err
		}
		if count >= 64 {
			return nil, errMultipartTooLarge
		}
		name := part.FormName()
		if name == "" {
			return nil, fmt.Errorf("multipart field is missing its name")
		}
		if _, exists := params[name]; exists {
			return nil, fmt.Errorf("duplicate multipart field")
		}
		limit := 64<<10 - fieldBytes
		if part.FileName() != "" {
			limit = apiexec.MaxMultipartFileBytes - fileBytes
		}
		data, err := io.ReadAll(io.LimitReader(part, int64(limit)+1))
		if err != nil {
			return nil, err
		}
		if len(data) > limit {
			return nil, errMultipartTooLarge
		}
		if part.FileName() == "" {
			fieldBytes += len(data)
			params[name] = string(data)
		} else {
			fileBytes += len(data)
			params[name] = map[string]any{
				"filename":       part.FileName(),
				"content_type":   part.Header.Get("Content-Type"),
				"content_base64": base64.StdEncoding.EncodeToString(data),
			}
		}
	}
}
