package tools

import (
	"fmt"
	"unicode/utf8"

	"github.com/owncloud/ocis-mcp-server/internal/docextract"
)

const (
	// maxTextBytes caps the text returned for a downloaded file (raw text or extracted).
	maxTextBytes = 100 * 1024
	// maxDocumentBytes caps how much of a file is downloaded. Office documents are ZIP
	// archives whose index sits at the end, so they must be fetched whole to be read.
	maxDocumentBytes = 20 << 20
)

type renderedContent struct {
	content       string
	truncated     bool
	extractedFrom string
}

// renderContent turns downloaded bytes into what a tool returns: the text of text files,
// the extracted text of office documents, or a short description of other binary files.
// tooBig reports that the download stopped at maxDocumentBytes.
func renderContent(data []byte, contentType, name string, tooBig bool) renderedContent {
	if isTextContentType(contentType) && utf8.Valid(data) {
		if len(data) > maxTextBytes {
			return renderedContent{content: string(data[:maxTextBytes]), truncated: true}
		}
		return renderedContent{content: string(data), truncated: tooBig}
	}

	if format, ok := docextract.Detect(contentType, name); ok {
		if tooBig {
			return renderedContent{content: fmt.Sprintf(
				"[%s document larger than %d MiB: too large to extract text]", format, maxDocumentBytes>>20)}
		}
		text, truncated, err := docextract.Extract(data, format, maxTextBytes)
		if err != nil {
			return renderedContent{content: fmt.Sprintf(
				"[%s document, %d bytes: text could not be extracted: %v]", format, len(data), err)}
		}
		return renderedContent{content: text, truncated: truncated, extractedFrom: string(format)}
	}

	size := fmt.Sprintf("%d bytes", len(data))
	if tooBig {
		size = fmt.Sprintf("more than %d MiB", maxDocumentBytes>>20)
	}
	return renderedContent{content: fmt.Sprintf("[Binary file, %s, type: %s]", size, contentType)}
}
