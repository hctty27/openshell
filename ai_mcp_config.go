package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/url"
	"os"
	"regexp"
	"strings"
)

const aiMCPConfigLimit = 64 * 1024
var aiMCPName = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$")
var aiMCPEnv = regexp.MustCompile("^[A-Za-z_][A-Za-z0-9_]{0,127}$")

type aiMCPServer struct {
	ID string `json:"id"`
	Enabled bool `json:"enabled"`
	URL string `json:"url"`
	TokenEnv string `json:"tokenEnv,omitempty"`
	AllowedTools []string `json:"allowedTools"`
}
type aiMCPConfig struct {
	Servers []aiMCPServer `json:"servers"`
}

func aiMCPValidateServer(s aiMCPServer) error {
	if !aiMCPName.MatchString(s.ID) {return errors.New("invalid MCP server ID")}
	u,err:=url.Parse(s.URL)
	if err!=nil||len(s.URL)>2048||u.Hostname()==""||u.User!=nil||u.RawQuery!=""||u.ForceQuery||u.Fragment!=""||u.Opaque!=""{
		return errors.New("MCP endpoint must be an absolute URL without credentials, query or fragment")
	}
	host:=u.Hostname()
	ip:=net.ParseIP(host)
	loopback:=strings.EqualFold(host,"localhost")||ip!=nil&&ip.IsLoopback()
	if u.Scheme!="https" && !(u.Scheme=="http"&&loopback){return errors.New("MCP requires HTTPS or loopback HTTP")}
	if s.TokenEnv!=""&&!aiMCPEnv.MatchString(s.TokenEnv){return errors.New("invalid MCP token environment variable")}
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
func aiMCPLoadConfig(name string)([]aiMCPServer,error){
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
	if len(config.Servers)>8{return nil,errors.New("MCP server limit is 8")}
	seen:=map[string]bool{}
	enabled:=[]aiMCPServer{}
	for _,s:=range config.Servers{
		if err=aiMCPValidateServer(s);err!=nil{return nil,err}
		if seen[s.ID]{return nil,errors.New("duplicate MCP server ID")}
		seen[s.ID]=true
		if s.Enabled{enabled=append(enabled,s)}
	}
	return enabled,nil
}
