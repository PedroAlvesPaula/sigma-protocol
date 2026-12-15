package server

import (
	"context"
	"encoding/hex"
	"fmt"
	"net"
	"time"

	"github.com/PedroAlvesPaula/sigma-protocol/internal/auth"
	"github.com/PedroAlvesPaula/sigma-protocol/internal/files"
	"github.com/PedroAlvesPaula/sigma-protocol/internal/proto"
	"github.com/PedroAlvesPaula/sigma-protocol/internal/wire"
	"github.com/PedroAlvesPaula/sigma-protocol/internal/xfer"
)

// O FIN_ACK do upload pode se perder; por esse tempo o servidor ainda
// reconfirma FINs repetidos de uma transferencia que ja acabou.
const finishedTTL = 10 * time.Second

// Protegido por Server.mu.
type session struct {
	id       uint64
	addr     string // datagramas de outro endereco sao ignorados
	nonce    []byte
	authed   bool
	lastSeen time.Time
	active   int

	// Requisicao repetida (mesmo Seq) recebe a mesma resposta sem reexecutar:
	// um GET retransmitido nao pode abrir uma segunda transferencia.
	hasLast  bool
	lastSeq  uint32
	lastResp []byte
}

// HELLO repetido cria outra sessao em vez de reaproveitar; a sobra expira
// sozinha e o servidor nao precisa casar HELLOs (que tem Session ID 0).
func (s *Server) handleHello(h wire.Header, addr net.Addr) {
	s.mu.Lock()
	if len(s.sessions) >= s.cfg.MaxSessions {
		s.mu.Unlock()
		s.reply(addr, wire.Header{Type: wire.TypeError, Ack: h.Seq},
			proto.ErrorPayload(proto.CodeBusy, "limite de sessoes atingido"))
		return
	}
	sess := &session{id: auth.NewID(), addr: addr.String(), nonce: auth.NewNonce(), lastSeen: time.Now()}
	s.sessions[sess.id] = sess
	s.mu.Unlock()

	payload, _ := proto.Marshal(proto.Challenge{Nonce: hex.EncodeToString(sess.nonce)})
	s.reply(addr, wire.Header{Type: wire.TypeChallenge, SessionID: sess.id, Ack: h.Seq}, payload)
	s.log.Debug("HELLO", "de", addr, "sessao", fmt.Sprintf("%016x", sess.id))
}

func (s *Server) handleRequest(ctx context.Context, h wire.Header, p []byte, addr net.Addr) {
	errReply := func(code, msg string) {
		s.reply(addr, wire.Header{Type: wire.TypeError, SessionID: h.SessionID, Ack: h.Seq}, proto.ErrorPayload(code, msg))
	}

	s.mu.Lock()
	sess := s.sessions[h.SessionID]
	if sess == nil || sess.addr != addr.String() {
		s.mu.Unlock()
		errReply(proto.CodeNotAuthenticated, "sessao inexistente ou expirada; autentique-se de novo")
		return
	}
	sess.lastSeen = time.Now()
	if sess.hasLast && h.Seq == sess.lastSeq {
		resp := sess.lastResp // requisicao retransmitida: mesma resposta
		s.mu.Unlock()
		s.conn.WriteTo(resp, addr)
		return
	}
	if sess.hasLast && h.Seq < sess.lastSeq {
		s.mu.Unlock()
		return // requisicao antiga atrasada
	}
	if h.Type != wire.TypeAuth && !sess.authed {
		s.mu.Unlock()
		errReply(proto.CodeNotAuthenticated, "sessao nao autenticada")
		return
	}
	s.mu.Unlock()

	var rh wire.Header
	var rp []byte
	var start func() // GET/PUT: so inicia depois de enviar a resposta
	switch h.Type {
	case wire.TypeAuth:
		rh, rp = s.doAuth(sess, p)
	case wire.TypeList:
		rh, rp = s.doList(p)
	case wire.TypeGet:
		rh, rp, start = s.doGet(ctx, sess, p, addr)
	case wire.TypePut:
		rh, rp, start = s.doPut(ctx, sess, p, addr)
	}
	rh.SessionID, rh.Ack = sess.id, h.Seq
	resp := s.reply(addr, rh, rp)

	s.mu.Lock()
	sess.hasLast, sess.lastSeq, sess.lastResp = true, h.Seq, resp
	s.mu.Unlock()

	if start != nil {
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			start()
		}()
	}
}

func errorResp(code, msg string) (wire.Header, []byte) {
	return wire.Header{Type: wire.TypeError}, proto.ErrorPayload(code, msg)
}

func errorFrom(err error) (wire.Header, []byte) {
	return errorResp(proto.CodeFor(err), err.Error())
}

func (s *Server) doAuth(sess *session, p []byte) (wire.Header, []byte) {
	var a proto.Auth
	if err := proto.Unmarshal(p, &a); err != nil {
		return errorFrom(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess.authed {
		return wire.Header{Type: wire.TypeAuthOK}, nil
	}
	if sess.nonce == nil || !auth.Verify(s.key, sess.id, sess.nonce, a.MAC) {
		// Desafio de uso unico: sem isso daria para testar varias senhas no mesmo nonce.
		sess.nonce = nil
		s.log.Warn("autenticacao recusada", "de", sess.addr)
		return errorResp(proto.CodeAuthFailed, "senha incorreta")
	}
	sess.authed, sess.nonce = true, nil
	s.log.Info("cliente autenticado", "de", sess.addr, "sessao", fmt.Sprintf("%016x", sess.id))
	return wire.Header{Type: wire.TypeAuthOK}, nil
}

func (s *Server) doList(p []byte) (wire.Header, []byte) {
	var req proto.ListReq
	if err := proto.Unmarshal(p, &req); err != nil {
		return errorFrom(err)
	}
	entries, err := s.cfg.Catalog.List()
	if err != nil {
		return errorFrom(err)
	}
	if req.Offset < 0 || req.Offset > len(entries) {
		return errorResp(proto.CodeBadRequest, fmt.Sprintf("offset %d fora da lista", req.Offset))
	}
	payload, err := ListPage(entries, req.Offset)
	if err != nil {
		return errorFrom(err)
	}
	return wire.Header{Type: wire.TypeListResult}, payload
}

// Tenta colocar uma entrada a mais ate o JSON nao caber. Quadratico, mas o
// payload e de ~1 KB, entao sao poucas entradas por pagina.
func ListPage(entries []files.Entry, offset int) ([]byte, error) {
	res := proto.ListResult{Files: []files.Entry{}, Next: -1}
	best, err := proto.Marshal(res)
	if err != nil {
		return nil, err
	}
	for i := offset; i < len(entries); i++ {
		res.Files = append(res.Files, entries[i])
		res.Next = i + 1
		if i+1 == len(entries) {
			res.Next = -1
		}
		b, err := proto.Marshal(res)
		if err != nil { // nao coube: fica a pagina anterior
			break
		}
		best = b
	}
	return best, nil
}

// Devolve vconn nil quando o limite de transferencias simultaneas foi atingido.
func (s *Server) beginTransfer(sess *session, addr net.Addr) (xfer.IDs, *vconn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.transfers) >= s.cfg.MaxTransfers {
		return xfer.IDs{}, nil
	}
	ids := xfer.IDs{Session: sess.id, Transfer: auth.NewID()}
	vc := newVConn(s.conn, addr)
	s.transfers[xferKey{ids.Session, ids.Transfer}] = &transfer{vc: vc, addr: addr.String()}
	sess.active++
	return ids, vc
}

func (s *Server) endTransfer(sess *session, ids xfer.IDs, vc *vconn, finalReply []byte) {
	vc.Close()
	key := xferKey{ids.Session, ids.Transfer}
	s.mu.Lock()
	delete(s.transfers, key)
	if finalReply != nil {
		s.finished[key] = finished{reply: finalReply, expires: time.Now().Add(finishedTTL)}
	}
	sess.active--
	sess.lastSeen = time.Now()
	s.mu.Unlock()
}

func (s *Server) doGet(ctx context.Context, sess *session, p []byte, addr net.Addr) (wire.Header, []byte, func()) {
	var req proto.GetReq
	if err := proto.Unmarshal(p, &req); err != nil {
		return fail(errorFrom(err))
	}
	f, size, err := s.cfg.Catalog.Open(req.Name)
	if err != nil {
		return fail(errorFrom(err))
	}
	sum, err := s.cfg.Catalog.Hash(req.Name)
	if err != nil {
		f.Close()
		return fail(errorFrom(err))
	}
	meta := files.NewMeta(req.Name, size, sum)
	payload, err := meta.Marshal()
	if err != nil {
		f.Close()
		return fail(errorFrom(err))
	}
	ids, vc := s.beginTransfer(sess, addr)
	if vc == nil {
		f.Close()
		return fail(errorResp(proto.CodeBusy, "limite de transferencias simultaneas atingido"))
	}

	// So roda depois que o META saiu, senao o primeiro DATA poderia chegar
	// antes e o cliente ainda nao teria a transferencia registrada.
	start := func() {
		defer f.Close()
		log := s.log.With("op", "GET", "arquivo", meta.Name, "cliente", addr.String(),
			"transfer", fmt.Sprintf("%016x", ids.Transfer))
		log.Info("inicio do envio", "bytes", size, "sha256_original", hex.EncodeToString(sum[:]))
		st, err := xfer.Send(ctx, vc, addr, ids, f, size, s.xferConfig(meta.Name, ids))
		s.endTransfer(sess, ids, vc, nil)
		if err != nil {
			log.Error("envio falhou", "erro", err, "retransmissoes", st.Retransmissions)
			return
		}
		log.Info("envio concluido", statsAttrs(st)...)
	}
	return wire.Header{Type: wire.TypeMeta, TransferID: ids.Transfer}, payload, start
}

func (s *Server) doPut(ctx context.Context, sess *session, p []byte, addr net.Addr) (wire.Header, []byte, func()) {
	meta, err := files.UnmarshalMeta(p)
	if err != nil {
		return fail(errorFrom(err))
	}
	sink, err := s.cfg.Catalog.NewSink(meta.Name, meta.Size, meta.SHA256)
	if err != nil {
		return fail(errorFrom(err))
	}
	ids, vc := s.beginTransfer(sess, addr)
	if vc == nil {
		sink.Abort()
		return fail(errorResp(proto.CodeBusy, "limite de transferencias simultaneas atingido"))
	}

	start := func() {
		log := s.log.With("op", "PUT", "arquivo", meta.Name, "cliente", addr.String(),
			"transfer", fmt.Sprintf("%016x", ids.Transfer))
		log.Info("inicio do recebimento", "bytes", meta.Size, "sha256_original", hex.EncodeToString(meta.SHA256[:]))
		st, err := xfer.Receive(ctx, vc, addr, ids, sink, meta.Size, s.xferConfig(meta.Name, ids), sink.Commit)

		// Guardada para reconfirmar FIN repetido depois do fim.
		var final wire.Header
		var payload []byte
		if err == nil {
			final = wire.Header{Type: wire.TypeFinAck, Ack: meta.Blocks()}
		} else {
			final = wire.Header{Type: wire.TypeError, Ack: meta.Blocks()}
			payload = proto.ErrorPayload(proto.CodeFor(err), err.Error())
			sink.Abort()
		}
		final.SessionID, final.TransferID = ids.Session, ids.Transfer
		buf := make([]byte, wire.MaxDatagram)
		n, _ := wire.Encode(buf, final, payload)
		s.endTransfer(sess, ids, vc, buf[:n])

		got := sink.Received()
		if err != nil {
			log.Error("recebimento falhou", "erro", err, "sha256_recebido", hex.EncodeToString(got[:]))
			return
		}
		log.Info("recebimento concluido", append(statsAttrs(st), "sha256_recebido", hex.EncodeToString(got[:]))...)
	}
	return wire.Header{Type: wire.TypeMetaAck, TransferID: ids.Transfer, Window: uint32(max(1, s.cfg.Xfer.Window))}, nil, start
}

func fail(h wire.Header, p []byte) (wire.Header, []byte, func()) { return h, p, nil }

// Copia a config por transferencia: o hook do dashboard e diferente em cada
// uma e a config compartilhada nao pode ser alterada com GETs concorrentes.
func (s *Server) xferConfig(name string, ids xfer.IDs) xfer.Config {
	cfg := s.cfg.Xfer
	if s.cfg.Progress != nil {
		cfg.OnProgress = s.cfg.Progress(name, ids.Transfer)
	}
	return cfg
}

func statsAttrs(st xfer.Stats) []any {
	a := []any{"bytes", st.Bytes, "duracao", st.Duration.Round(time.Millisecond),
		"blocos", st.Blocks, "data_enviados", st.DataSent, "retransmissoes", st.Retransmissions,
		"duplicatas", st.Duplicates, "corrompidos", st.Corrupt}
	if st.RTTSamples > 0 {
		a = append(a, "rtt_medio", st.RTTAvg.Round(time.Microsecond))
	}
	return a
}
