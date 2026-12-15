// Package proto tem os payloads das mensagens de controle (docs/protocolo.md,
// secao 9). JSON porque o controle e raro e pequeno: legibilidade na captura
// vale mais que alguns bytes. So o DATA usa payload binario.
package proto

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/PedroAlvesPaula/sigma-protocol/internal/files"
	"github.com/PedroAlvesPaula/sigma-protocol/internal/wire"
)

const (
	CodeHashMismatch     = "HASH_MISMATCH"     // SHA-256 recebido difere do original
	CodeTimeout          = "TIMEOUT"           // par parou de responder
	CodeBadRequest       = "BAD_REQUEST"       // payload malformado ou nome invalido
	CodeNotFound         = "NOT_FOUND"         // arquivo inexistente
	CodeNoSpace          = "NO_SPACE"          // falta de espaco em disco
	CodeInternal         = "INTERNAL"          // falha inesperada
	CodeAuthFailed       = "AUTH_FAILED"       // senha incorreta
	CodeNotAuthenticated = "NOT_AUTHENTICATED" // sessao inexistente ou nao autenticada
	CodeExists           = "EXISTS"            // upload de nome que ja existe
	CodeTooLarge         = "TOO_LARGE"         // arquivo maior que o maximo
	CodeBusy             = "BUSY"              // limite de sessoes/transferencias
)

var ErrBadPayload = errors.New("proto: payload invalido")

type RemoteError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *RemoteError) Error() string {
	return fmt.Sprintf("erro remoto %s: %s", e.Code, e.Message)
}

func IsCode(err error, code string) bool {
	var re *RemoteError
	return errors.As(err, &re) && re.Code == code
}

type Challenge struct {
	Nonce string `json:"nonce"` // 32 bytes em hexadecimal
}

type Auth struct {
	MAC string `json:"mac"` // hex, ver internal/auth
}

// LIST e paginado porque um catalogo grande nao cabe em um datagrama e o
// controle nao tem fragmentacao.
type ListReq struct {
	Offset int `json:"offset"`
}

type ListResult struct {
	Files []files.Entry `json:"files"`
	Next  int           `json:"next"` // -1 na ultima pagina
}

type GetReq struct {
	Name string `json:"name"`
}

// O PONG ecoa o nonce para casar resposta com pedido.
type Ping struct {
	Nonce string `json:"nonce"`
}

// SetEscapeHTML(false): o escape trocaria <, > e & por \u00XX e um nome de
// arquivo valido poderia deixar de caber no datagrama.
func Marshal(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBadPayload, err)
	}
	b := bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
	if len(b) > wire.MaxPayload {
		return nil, fmt.Errorf("%w: %d bytes (maximo %d)", ErrBadPayload, len(b), wire.MaxPayload)
	}
	return b, nil
}

func Unmarshal(p []byte, v any) error {
	if err := json.Unmarshal(p, v); err != nil {
		return fmt.Errorf("%w: %w", ErrBadPayload, err)
	}
	return nil
}

func ErrorPayload(code, message string) []byte {
	const maxMsg = 900
	if len(message) > maxMsg {
		message = message[:maxMsg] + "..."
	}
	b, err := Marshal(RemoteError{Code: code, Message: message})
	if err != nil { // inalcancavel com os codigos definidos acima
		b, _ = Marshal(RemoteError{Code: CodeInternal, Message: "erro"})
	}
	return b
}

// Nunca retorna nil: um ERROR ilegivel ainda e um erro, e o chamador nao
// deve tratar isso como sucesso.
func ParseError(p []byte) *RemoteError {
	var e RemoteError
	if err := json.Unmarshal(p, &e); err != nil || e.Code == "" {
		return &RemoteError{Code: CodeInternal, Message: fmt.Sprintf("ERROR malformado: %q", p)}
	}
	return &e
}

func CodeFor(err error) string {
	var re *RemoteError
	switch {
	case errors.As(err, &re):
		return re.Code
	case errors.Is(err, files.ErrNotFound):
		return CodeNotFound
	case errors.Is(err, files.ErrExists):
		return CodeExists
	case errors.Is(err, files.ErrTooLarge):
		return CodeTooLarge
	case errors.Is(err, files.ErrInvalidName), errors.Is(err, files.ErrBadMeta),
		errors.Is(err, ErrBadPayload):
		return CodeBadRequest
	case errors.Is(err, files.ErrSizeMismatch):
		return CodeBadRequest
	}
	if _, ok := files.IsHashMismatch(err); ok {
		return CodeHashMismatch
	}
	if isNoSpace(err) {
		return CodeNoSpace
	}
	return CodeInternal
}
