package libvirt

import (
	"errors"
	"net"
	"os"
)

func socketPair() (net.Conn, *os.File, error) { return nil, nil, errors.ErrUnsupported }

func sendFile(net.Conn, *os.File) error { return errors.ErrUnsupported }
