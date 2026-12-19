package main

import (
	"encoding/json"

	conduitv1 "github.com/cestila/ConduitOmniChat/sdk/conduitv1"
	"google.golang.org/protobuf/encoding/protojson"
)

func protojsonMarshal(poll *conduitv1.ProtoPoll) (json.RawMessage, error) {
	b, err := protojson.Marshal(poll)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(b), nil
}

func protojsonUnmarshal(data json.RawMessage, poll *conduitv1.ProtoPoll) error {
	return protojson.Unmarshal(data, poll)
}
