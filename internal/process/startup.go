package process

import (
	"errors"
)

func StartupError(ack []byte, noAck string) error {
	if string(ack) == "ok" {
		return nil
	}
	if len(ack) > 0 {
		return errors.New(string(ack))
	}
	return errors.New(noAck)
}
