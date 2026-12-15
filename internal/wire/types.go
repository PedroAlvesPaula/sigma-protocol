package wire

import "fmt"

// Codigos agrupados pelo nibble alto (0x0_ autenticacao, 0x1_ operacoes,
// 0x2_ transferencia, 0x3_ diversos) para ficarem legiveis numa captura.
// Zero fica reservado como invalido, assim um buffer zerado nunca passa.
type MsgType uint8

const (
	TypeHello     MsgType = 0x01
	TypeChallenge MsgType = 0x02
	TypeAuth      MsgType = 0x03
	TypeAuthOK    MsgType = 0x04

	TypeList       MsgType = 0x10
	TypeListResult MsgType = 0x11
	TypeGet        MsgType = 0x12
	TypePut        MsgType = 0x13

	TypeMeta    MsgType = 0x20
	TypeMetaAck MsgType = 0x21
	TypeData    MsgType = 0x22
	TypeAck     MsgType = 0x23
	TypeFin     MsgType = 0x24
	TypeFinAck  MsgType = 0x25

	TypeError MsgType = 0x30
	TypePing  MsgType = 0x31
	TypePong  MsgType = 0x32
)

var typeNames = map[MsgType]string{
	TypeHello:      "HELLO",
	TypeChallenge:  "CHALLENGE",
	TypeAuth:       "AUTH",
	TypeAuthOK:     "AUTH_OK",
	TypeList:       "LIST",
	TypeListResult: "LIST_RESULT",
	TypeGet:        "GET",
	TypePut:        "PUT",
	TypeMeta:       "META",
	TypeMetaAck:    "META_ACK",
	TypeData:       "DATA",
	TypeAck:        "ACK",
	TypeFin:        "FIN",
	TypeFinAck:     "FIN_ACK",
	TypeError:      "ERROR",
	TypePing:       "PING",
	TypePong:       "PONG",
}

func (t MsgType) Valid() bool {
	_, ok := typeNames[t]
	return ok
}

func (t MsgType) String() string {
	if name, ok := typeNames[t]; ok {
		return name
	}
	return fmt.Sprintf("UNKNOWN(0x%02x)", uint8(t))
}
