package translate

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
)

func decodeJSONObjectWithNumbers(body []byte) (map[string]any, error) {
	var request map[string]any
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if err := decoder.Decode(&request); err != nil {
		return nil, err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		if err != nil {
			return nil, err
		}
		return nil, errors.New("trailing JSON value")
	}
	return request, nil
}
