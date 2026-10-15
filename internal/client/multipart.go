package client

import (
	"bytes"
	"mime/multipart"
	"path/filepath"
)

// newMultipart writes a single "file" part into buf and returns the Content-Type.
func newMultipart(buf *bytes.Buffer, filename string, data []byte) string {
	mw := multipart.NewWriter(buf)
	fw, _ := mw.CreateFormFile("file", filepath.Base(filename))
	fw.Write(data)
	mw.Close()
	return mw.FormDataContentType()
}
