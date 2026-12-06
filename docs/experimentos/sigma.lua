local sigma = Proto("sigma", "Sigma Protocol")
local names = {
 [0x01]="HELLO",[0x02]="CHALLENGE",[0x03]="AUTH",[0x04]="AUTH_OK",
 [0x12]="GET",[0x20]="META",[0x22]="DATA",[0x23]="ACK",
 [0x24]="FIN",[0x25]="FIN_ACK",[0x31]="PING",[0x32]="PONG"
}
local kind = ProtoField.uint8("sigma.type","Tipo",base.HEX,names)
local seq = ProtoField.uint32("sigma.seq","Sequencia",base.DEC)
local ack = ProtoField.uint32("sigma.ack","ACK",base.DEC)
local window = ProtoField.uint32("sigma.window","Janela anunciada",base.DEC)
sigma.fields={kind,seq,ack,window}
function sigma.dissector(buf,pinfo,tree)
 if buf:len()<44 or buf(0,4):uint()~=0x53474d41 then return 0 end
 local t=buf(5,1):uint()
 local name=names[t] or string.format("Tipo 0x%02x",t)
 local desc=(" %s | %s"):format(tostring(pinfo.src_port),tostring(pinfo.dst_port))
 if t==0x22 or t==0x31 then desc=desc.." | Seq="..buf(24,4):uint() end
 if t==0x23 or t==0x32 then desc=desc.." | ACK="..buf(28,4):uint() end
 pinfo.cols.protocol="SIGMA"
 pinfo.cols.info=name..desc
 local node=tree:add(sigma,buf(),"Sigma Protocol: "..name)
 node:add(kind,buf(5,1))
 node:add(seq,buf(24,4))
 node:add(ack,buf(28,4))
 node:add(window,buf(32,4))
 return buf:len()
end
local ports=DissectorTable.get("udp.port")
for _,port in ipairs({19411,19412,19413}) do ports:add(port,sigma) end
