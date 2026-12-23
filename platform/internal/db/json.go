package db

import (
	"encoding/json"

	"github.com/kadirjohn/amdl-platform/internal/domain"
)

func jsonMarshalModes(modes []domain.DeliveryMode) (string, error) {
	b, err := json.Marshal(modes)
	return string(b), err
}

func jsonUnmarshalModes(s string, out *[]domain.DeliveryMode) error {
	if s == "" {
		return nil
	}
	return json.Unmarshal([]byte(s), out)
}
