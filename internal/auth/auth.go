// Package auth faz a autenticacao por desafio/resposta (docs/protocolo.md 9.2).
//
// A senha nunca trafega: o servidor manda um nonce de uso unico e o cliente
// responde HMAC-SHA256(SHA-256(senha), SessionID || nonce). Incluir o
// SessionID impede reaproveitar uma resposta capturada em outra sessao.
//
// Limitacoes conhecidas: sem confidencialidade, o servidor nao se autentica e
// quem captura desafio+resposta pode testar senhas fracas offline.
package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
)

const NonceLen = 32

func Key(password string) [sha256.Size]byte {
	return sha256.Sum256([]byte(password))
}

func NewNonce() []byte {
	n := make([]byte, NonceLen)
	rand.Read(n)
	return n
}

// Zero e reservado para "sem sessao/transferencia" no cabecalho.
func NewID() uint64 {
	for {
		var b [8]byte
		rand.Read(b[:])
		if id := binary.BigEndian.Uint64(b[:]); id != 0 {
			return id
		}
	}
}

func MAC(key [sha256.Size]byte, session uint64, nonce []byte) []byte {
	m := hmac.New(sha256.New, key[:])
	var sid [8]byte
	binary.BigEndian.PutUint64(sid[:], session)
	m.Write(sid[:])
	m.Write(nonce)
	return m.Sum(nil)
}

// hmac.Equal compara em tempo constante para nao vazar, pelo tempo de
// resposta, quantos bytes do MAC estavam certos.
func Verify(key [sha256.Size]byte, session uint64, nonce []byte, macHex string) bool {
	got, err := hex.DecodeString(macHex)
	if err != nil {
		return false
	}
	return hmac.Equal(got, MAC(key, session, nonce))
}
