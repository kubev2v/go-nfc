package vsphere

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/xml"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"

	"github.com/kubev2v/go-nfc/internal/tlspin"
)

// Ticket holds NFC session credentials from NfcGetVmFiles.
type Ticket struct {
	Port           int
	SessionID      string
	SSLThumbprint  string
	ServiceVersion string
	Service        string // e.g. vpxa-nfc or nfc
	NfcHost        string // host to connect for port 902
	NfcServiceRef  string // moRef value for NfcService
}

type nfcGetVmFilesResponse struct {
	XMLName xml.Name `xml:"Envelope"`
	Body    struct {
		Response struct {
			Returnval struct {
				Host           string `xml:"host"`
				Port           string `xml:"port"`
				SessionID      string `xml:"sessionId"`
				SSLThumbprint  string `xml:"sslThumbprint"`
				ServiceVersion string `xml:"serviceVersion"`
				Service        string `xml:"service"`
			} `xml:"returnval"`
		} `xml:"NfcGetVmFilesResponse"`
		Fault *soapFault `xml:"Fault"`
	} `xml:"Body"`
}

type soapFault struct {
	Faultstring string `xml:"faultstring"`
	Detail      string `xml:"detail"`
}

type ticketRequest struct {
	sdkURL        string
	cookie        string
	apiVersion    string
	insecure      bool
	thumbprint    string
	nfcServiceRef string
	vmMoRef       string
	nfcHost       string
}

// GetNfcTicket calls NfcGetVmFiles against the given host using the session cookie.
func (c *Client) GetNfcTicket(ctx context.Context, nfcHost, nfcServiceRef string) (*Ticket, error) {
	return c.getNfcTicket(ctx, ticketRequest{
		sdkURL:        sdkURLForHost(nfcHost, c.Port),
		cookie:        c.APICookie,
		apiVersion:    c.APIVersion,
		insecure:      c.Insecure,
		thumbprint:    c.Thumbprint,
		nfcServiceRef: nfcServiceRef,
		vmMoRef:       c.VMRef.Value,
		nfcHost:       nfcHost,
	})
}

func (c *Client) getNfcTicket(ctx context.Context, req ticketRequest) (*Ticket, error) {
	if req.nfcServiceRef == "" {
		if c.VimClient != nil && c.VimClient.Client.ServiceContent.About.ApiType == "VirtualCenter" {
			req.nfcServiceRef = "nfcService"
		} else {
			req.nfcServiceRef = "ha-nfc-service"
		}
	}
	if req.nfcHost == "" {
		req.nfcHost = c.Host
	}

	body := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<soapenv:Envelope
      xmlns:soapenc="http://schemas.xmlsoap.org/soap/encoding/"
      xmlns:soapenv="http://schemas.xmlsoap.org/soap/envelope/"
      xmlns:xsd="http://www.w3.org/2001/XMLSchema"
      xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">
  <soapenv:Body>
    <NfcGetVmFiles xmlns="urn:vim25">
      <_this type="NfcService">%s</_this>
      <vm type="VirtualMachine">%s</vm>
    </NfcGetVmFiles>
  </soapenv:Body>
</soapenv:Envelope>`, req.nfcServiceRef, req.vmMoRef)

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, req.sdkURL, bytes.NewReader([]byte(body)))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "text/xml")
	httpReq.Header.Set("SOAPAction", fmt.Sprintf(`"urn:vim25/%s"`, req.apiVersion))
	if req.cookie != "" {
		httpReq.Header.Set("Cookie", req.cookie)
	}

	tr := http.DefaultTransport.(*http.Transport).Clone()
	switch {
	case req.thumbprint != "": // checked even with insecure
		u, err := url.Parse(req.sdkURL)
		if err != nil {
			return nil, fmt.Errorf("parse sdk url: %w", err)
		}
		tr.TLSClientConfig = tlspin.Config(u.Hostname(), req.thumbprint)
	case req.insecure:
		tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec
	}
	client := &http.Client{Transport: tr}

	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("NfcGetVmFiles request: %w", err)
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("NfcGetVmFiles HTTP %d: %s", resp.StatusCode, truncate(string(data), 512))
	}

	var parsed nfcGetVmFilesResponse
	if err := xml.Unmarshal(data, &parsed); err != nil {
		return nil, fmt.Errorf("parse NfcGetVmFiles response: %w", err)
	}
	if parsed.Body.Fault != nil {
		return nil, fmt.Errorf("NfcGetVmFiles fault: %s", parsed.Body.Fault.Faultstring)
	}

	rv := parsed.Body.Response.Returnval
	port, err := strconv.Atoi(rv.Port)
	if err != nil {
		return nil, fmt.Errorf("invalid port %q: %w", rv.Port, err)
	}
	if rv.SessionID == "" || rv.SSLThumbprint == "" {
		return nil, fmt.Errorf("NfcGetVmFiles missing sessionId/thumbprint in response")
	}

	nfcHost := req.nfcHost
	if rv.Host != "" {
		nfcHost = rv.Host
	}

	return &Ticket{
		Port:           port,
		SessionID:      rv.SessionID,
		SSLThumbprint:  rv.SSLThumbprint,
		ServiceVersion: rv.ServiceVersion,
		Service:        rv.Service,
		NfcHost:        nfcHost,
		NfcServiceRef:  req.nfcServiceRef,
	}, nil
}

// AcquireTicket obtains an NFC session ticket for the target VM.
// ESXi direct login uses ha-nfc-service; vCenter uses nfcService (vpxa-nfc).
func (c *Client) AcquireTicket(ctx context.Context) (*Ticket, error) {
	nfcServiceRef := "ha-nfc-service"
	if c.VimClient != nil && c.VimClient.Client.ServiceContent.About.ApiType == "VirtualCenter" {
		nfcServiceRef = "nfcService"
	}
	return c.GetNfcTicket(ctx, c.Host, nfcServiceRef)
}

func sdkURLForHost(host string, port int) string {
	if port == 0 {
		port = 443
	}
	if h, p, err := net.SplitHostPort(host); err == nil {
		return fmt.Sprintf("https://%s/sdk", net.JoinHostPort(h, p))
	}
	return fmt.Sprintf("https://%s/sdk", net.JoinHostPort(host, strconv.Itoa(port)))
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
