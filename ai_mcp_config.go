package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const aiMCPConfigLimit = 64 * 1024
var aiMCPName = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$")
var aiMCPEnv = regexp.MustCompile("^[A-Za-z_][A-Za-z0-9_]{0,127}$")

type aiMCPServer struct {
	ID string `json:"id"`
	Enabled bool `json:"enabled"`
	Transport string `json:"transport,omitempty"`
	ProtocolVersion string `json:"protocolVersion,omitempty"`
	URL string `json:"url,omitempty"`
	Command string `json:"command,omitempty"`
	Args []string `json:"args,omitempty"`
	Env []string `json:"env,omitempty"`
	TokenEnv string `json:"tokenEnv,omitempty"`
	AllowedTools []string `json:"allowedTools"`
}
type aiMCPConfig struct {
	Servers []aiMCPServer `json:"servers"`
}

func aiMCPValidateServer(s aiMCPServer) error {
	if !aiMCPName.MatchString(s.ID) {return errors.New("invalid MCP server ID")}
	if s.ProtocolVersion!=""&&s.ProtocolVersion!="2025-11-25"&&s.ProtocolVersion!="2025-06-18"&&s.ProtocolVersion!="2026-07-28"{return errors.New("unsupported MCP protocol version")}
	if s.Transport=="stdio"&&s.ProtocolVersion=="2026-07-28"{return errors.New("new protocol is currently supported only for HTTP")}
	if s.Transport=="stdio"{
		if s.URL!=""||s.TokenEnv!=""||!filepath.IsAbs(s.Command)||len(s.Command)>4096||strings.ContainsAny(s.Command,"\x00\r\n"){return errors.New("stdio requires an absolute executable path and no URL or tokenEnv")}
		if len(s.Args)>64||len(s.Env)>32{return errors.New("stdio argument or environment limit exceeded")}
		for _,arg:=range s.Args{if len(arg)>4096||strings.ContainsRune(arg,0){return errors.New("invalid stdio argument")}}
		for _,key:=range s.Env{if !aiMCPEnv.MatchString(key){return errors.New("invalid stdio environment name")}}
	} else {
		if s.Transport!=""&&s.Transport!="http"{return errors.New("invalid MCP transport")}
		if s.Command!=""||len(s.Args)!=0||len(s.Env)!=0{return errors.New("HTTP MCP cannot specify a local command")}
	u,err:=url.Parse(s.URL)
	if err!=nil||len(s.URL)>2048||u.Hostname()==""||u.User!=nil||u.RawQuery!=""||u.ForceQuery||u.Fragment!=""||u.Opaque!=""{
		return errors.New("MCP endpoint must be an absolute URL without credentials, query or fragment")
	}
	host:=u.Hostname()
	ip:=net.ParseIP(host)
	loopback:=strings.EqualFold(host,"localhost")||ip!=nil&&ip.IsLoopback()
	if u.Scheme!="https" && !(u.Scheme=="http"&&loopback){return errors.New("MCP requires HTTPS or loopback HTTP")}
	if s.TokenEnv!=""&&!aiMCPEnv.MatchString(s.TokenEnv){return errors.New("invalid MCP token environment variable")}
	}
	if len(s.AllowedTools)==0||len(s.AllowedTools)>64{return errors.New("MCP server requires an explicit tool allowlist (1-64 tools)")}
	seen:=map[string]bool{}
	for _,name:=range s.AllowedTools{
		if !aiMCPName.MatchString(name)||seen[name]{return errors.New("invalid or duplicate MCP tool name")}
		seen[name]=true
	}
	return nil
}
func (s aiMCPServer) permits(name string)bool{
	for _,allowed:=range s.AllowedTools{if allowed==name{return true}}
	return false
}

// The model cannot edit this configuration, pass arbitrary URLs or supply
// transport headers. It is a user-owned file, loaded once per AI task.
func aiMCPReadConfig(name string)([]aiMCPServer,error){
	if name==""{return nil,nil}
	f,err:=os.Open(name)
	if errors.Is(err,os.ErrNotExist){return nil,nil}
	if err!=nil{return nil,err}
	defer f.Close()
	raw,err:=io.ReadAll(io.LimitReader(f,aiMCPConfigLimit+1))
	if err!=nil{return nil,err}
	if len(raw)>aiMCPConfigLimit{return nil,errors.New("MCP configuration exceeds 64 KiB")}
	var config aiMCPConfig
	decoder:=json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err=decoder.Decode(&config);err!=nil{return nil,errors.New("invalid MCP configuration JSON")}
	if decoder.Decode(new(any))!=io.EOF{return nil,errors.New("trailing MCP configuration data")}
	if err=aiMCPValidateConfig(config.Servers);err!=nil{return nil,err}
	return config.Servers,nil
}

func aiMCPValidateConfig(servers []aiMCPServer)error{
	if len(servers)>8{return errors.New("MCP server limit is 8")}
	seen:=map[string]bool{}
	for _,s:=range servers{
		if err:=aiMCPValidateServer(s);err!=nil{return err}
		if seen[s.ID]{return errors.New("duplicate MCP server ID")}
		seen[s.ID]=true
	}
	return nil
}

func aiMCPLoadConfig(name string)([]aiMCPServer,error){
	servers,err:=aiMCPReadConfig(name)
	if err!=nil{return nil,err}
	enabled:=[]aiMCPServer{}
	for _,s:=range servers{if s.Enabled{enabled=append(enabled,s)}}
	return enabled,nil
}

func aiMCPSaveConfig(name string,servers []aiMCPServer)error{
	if name==""{return errors.New("MCP configuration path unavailable")}
	if err:=aiMCPValidateConfig(servers);err!=nil{return err}
	raw,err:=json.MarshalIndent(aiMCPConfig{Servers:servers},"","  ")
	if err!=nil{return err}
	if len(raw)>aiMCPConfigLimit{return errors.New("MCP configuration exceeds 64 KiB")}
	f,err:=os.CreateTemp(filepath.Dir(name),".mcp-*.tmp")
	if err!=nil{return err}
	defer os.Remove(f.Name())
	_,err=f.Write(raw)
	if err==nil{err=f.Sync()}
	closeErr:=f.Close()
	if err!=nil{return err}
	if closeErr!=nil{return closeErr}
	return os.Rename(f.Name(),name)
}

func (s aiMCPServer) destination()string{
	if s.Transport=="stdio"{
		raw,_:=json.Marshal(s.Args)
		return "local executable: "+s.Command+"\nArguments: "+string(raw)+"\nEnvironment names: "+strings.Join(s.Env,", ")
	}
	return s.URL
}
