// Package wire implementa o formato binario dos datagramas (docs/protocolo.md).
//
// Cabecalho fixo de 44 bytes + payload, tudo em big-endian. O limite de 1200
// bytes por datagrama evita fragmentacao IP em redes com MTU 1500; em caminhos
// com MTU menor ainda pode fragmentar.
package wire

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
)

const (
	Magic       uint32 = 0x53474D41 // "SGMA", facilita achar os pacotes numa captura
	Version     uint8  = 1
	HeaderLen          = 44
	MaxDatagram        = 1200
	MaxPayload         = MaxDatagram - HeaderLen
)

const (
	offMagic      = 0
	offVersion    = 4
	offType       = 5
	offFlags      = 6
	offSessionID  = 8
	offTransferID = 16
	offSeq        = 24
	offAck        = 28
	offWindow     = 32
	offPayloadLen = 36
	offHeaderLen  = 38
	offChecksum   = 40
)

var (
	ErrShort           = errors.New("wire: datagrama menor que o cabecalho")
	ErrBadMagic        = errors.New("wire: magic invalido")
	ErrVersion         = errors.New("wire: versao nao suportada")
	ErrLength          = errors.New("wire: tamanho inconsistente")
	ErrChecksum        = errors.New("wire: checksum invalido")
	ErrFlags           = errors.New("wire: flags reservadas diferentes de zero")
	ErrType            = errors.New("wire: tipo de mensagem desconhecido")
	ErrPayloadTooLarge = errors.New("wire: payload excede o maximo")
	ErrShortBuffer     = errors.New("wire: buffer de destino insuficiente")
)

// CRC32C porque o checksum de 16 bits do UDP e fraco (e opcional no IPv4).
// O Go calcula com instrucao de hardware, entao o custo por bloco e baixo.
// Protege contra corrupcao acidental; a integridade do arquivo vem do SHA-256.
var castagnoli = crc32.MakeTable(crc32.Castagnoli)

type Header struct {
	Magic      uint32
	Version    uint8
	Type       MsgType
	Flags      uint16
	SessionID  uint64
	TransferID uint64
	Seq        uint32
	Ack        uint32
	Window     uint32
	PayloadLen uint16
	HeaderLen  uint16
	Checksum   uint32
}

// Magic, Version, PayloadLen, HeaderLen e Checksum de h sao ignorados e
// calculados aqui. payload pode apontar para dst[HeaderLen:], o que deixa o
// chamador montar o payload direto no buffer de envio, sem copia extra.
func Encode(dst []byte, h Header, payload []byte) (int, error) {
	if len(payload) > MaxPayload {
		return 0, fmt.Errorf("%w: %d bytes (maximo %d)", ErrPayloadTooLarge, len(payload), MaxPayload)
	}
	if !h.Type.Valid() {
		return 0, fmt.Errorf("%w: %d", ErrType, uint8(h.Type))
	}
	if h.Flags != 0 {
		return 0, fmt.Errorf("%w: 0x%04x", ErrFlags, h.Flags)
	}
	n := HeaderLen + len(payload)
	if len(dst) < n {
		return 0, fmt.Errorf("%w: precisa de %d bytes, tem %d", ErrShortBuffer, n, len(dst))
	}

	b := dst[:n]
	// Copia o payload antes de escrever o cabecalho: se ele ja estiver em
	// b[HeaderLen:], a copia e um no-op e nada e sobrescrito.
	copy(b[HeaderLen:], payload)

	be := binary.BigEndian
	be.PutUint32(b[offMagic:], Magic)
	b[offVersion] = Version
	b[offType] = byte(h.Type)
	be.PutUint16(b[offFlags:], h.Flags)
	be.PutUint64(b[offSessionID:], h.SessionID)
	be.PutUint64(b[offTransferID:], h.TransferID)
	be.PutUint32(b[offSeq:], h.Seq)
	be.PutUint32(b[offAck:], h.Ack)
	be.PutUint32(b[offWindow:], h.Window)
	be.PutUint16(b[offPayloadLen:], uint16(len(payload)))
	be.PutUint16(b[offHeaderLen:], HeaderLen)
	be.PutUint32(b[offChecksum:], 0)
	be.PutUint32(b[offChecksum:], crc32.Checksum(b, castagnoli))
	return n, nil
}

// A ordem das validacoes segue docs/protocolo.md: primeiro o que e barato e
// descarta lixo de outras aplicacoes (tamanho, magic, versao), depois o CRC.
// Sessao e transferencia ficam para o transporte.
//
// O payload devolvido aponta para dentro de datagram; quem for guarda-lo
// alem da vida do buffer precisa copiar.
func Decode(datagram []byte) (Header, []byte, error) {
	var h Header
	if len(datagram) < HeaderLen {
		return h, nil, fmt.Errorf("%w: %d bytes", ErrShort, len(datagram))
	}

	be := binary.BigEndian
	h.Magic = be.Uint32(datagram[offMagic:])
	if h.Magic != Magic {
		return h, nil, fmt.Errorf("%w: 0x%08x", ErrBadMagic, h.Magic)
	}
	h.Version = datagram[offVersion]
	if h.Version != Version {
		return h, nil, fmt.Errorf("%w: %d", ErrVersion, h.Version)
	}
	h.HeaderLen = be.Uint16(datagram[offHeaderLen:])
	if h.HeaderLen != HeaderLen {
		return h, nil, fmt.Errorf("%w: header length %d (esperado %d)", ErrLength, h.HeaderLen, HeaderLen)
	}
	h.PayloadLen = be.Uint16(datagram[offPayloadLen:])
	if h.PayloadLen > MaxPayload {
		return h, nil, fmt.Errorf("%w: payload length %d (maximo %d)", ErrLength, h.PayloadLen, MaxPayload)
	}
	if got := len(datagram) - HeaderLen; int(h.PayloadLen) != got {
		return h, nil, fmt.Errorf("%w: payload length %d, mas o datagrama traz %d bytes", ErrLength, h.PayloadLen, got)
	}

	h.Checksum = be.Uint32(datagram[offChecksum:])
	var zero [4]byte
	sum := crc32.Update(0, castagnoli, datagram[:offChecksum])
	sum = crc32.Update(sum, castagnoli, zero[:])
	sum = crc32.Update(sum, castagnoli, datagram[HeaderLen:])
	if sum != h.Checksum {
		return h, nil, fmt.Errorf("%w: recebido 0x%08x, calculado 0x%08x", ErrChecksum, h.Checksum, sum)
	}

	h.Flags = be.Uint16(datagram[offFlags:])
	if h.Flags != 0 {
		return h, nil, fmt.Errorf("%w: 0x%04x", ErrFlags, h.Flags)
	}
	h.Type = MsgType(datagram[offType])
	if !h.Type.Valid() {
		return h, nil, fmt.Errorf("%w: %d", ErrType, uint8(h.Type))
	}

	h.SessionID = be.Uint64(datagram[offSessionID:])
	h.TransferID = be.Uint64(datagram[offTransferID:])
	h.Seq = be.Uint32(datagram[offSeq:])
	h.Ack = be.Uint32(datagram[offAck:])
	h.Window = be.Uint32(datagram[offWindow:])

	end := HeaderLen + int(h.PayloadLen)
	return h, datagram[HeaderLen:end:end], nil
}
