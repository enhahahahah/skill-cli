package capability

import (
	"sort"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
)

// ResponseStream describes one streaming response declared by an operation.
type ResponseStream struct {
	Status      string         `json:"status"`
	ContentType string         `json:"contentType"`
	ItemSchema  map[string]any `json:"itemSchema,omitempty"`
}

func operationHasSSE(o operation) bool {
	if o.op == nil || o.op.Responses == nil {
		return false
	}
	for status, response := range o.op.Responses.Map() {
		if !streamSuccessStatus(status) || response == nil || response.Value == nil {
			continue
		}
		for mediaType, media := range response.Value.Content {
			if media != nil && isEventStream(mediaType) {
				return true
			}
		}
	}
	return false
}

func describeResponseStreams(o operation, definitions openapi3.Schemas) []ResponseStream {
	if o.op == nil || o.op.Responses == nil {
		return nil
	}
	var streams []ResponseStream
	for status, response := range o.op.Responses.Map() {
		if !streamSuccessStatus(status) || response == nil || response.Value == nil {
			continue
		}
		for mediaType, media := range response.Value.Content {
			if media == nil || !isEventStream(mediaType) {
				continue
			}
			stream := ResponseStream{Status: status, ContentType: mediaType}
			if media.ItemSchema != nil {
				stream.ItemSchema = bundleOpenAPISchema(media.ItemSchema, definitions)
			}
			streams = append(streams, stream)
		}
	}
	sort.Slice(streams, func(i, j int) bool {
		if streams[i].Status != streams[j].Status {
			return streams[i].Status < streams[j].Status
		}
		return streams[i].ContentType < streams[j].ContentType
	})
	return streams
}

func streamSuccessStatus(status string) bool {
	return status == "default" || strings.EqualFold(status, "2XX") ||
		len(status) == 3 && status[0] == '2' && status[1] >= '0' && status[1] <= '9' && status[2] >= '0' && status[2] <= '9'
}
