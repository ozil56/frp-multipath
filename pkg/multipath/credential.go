package multipath

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"errors"
	"io"
	"regexp"
)

const keyALPN = "frp-rdp-multipath/2"
const keyTCPALPN = "frp-rdp-multipath-tcp/2"
const visitALPN = "frp-rdp-multipath/3"
const visitTCPALPN = "frp-rdp-multipath-tcp/3"
const concurrentALPN = "frp-multipath/4"
const concurrentTCPALPN = "frp-multipath-tcp/4"
const proofLabel = "EXPORTER-FRP-RDP-MULTIPATH-V2"

var targetName = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$")

func ValidateCredential(name, credential string) error {
	if !targetName.MatchString(name) {
		return errors.New("multipath target name must use 1–64 letters, digits, underscores or hyphens")
	}
	if len(credential) < 24 || len(credential) > 256 {
		return errors.New("multipath credential must be 24–256 bytes")
	}
	return nil
}

type endpointCredential struct{ name, role, secret string }

func credentialSlot(name, role string) string { return "key/" + name + "/" + role }

func credentialProof(state tls.ConnectionState, header []byte, secret string) ([]byte, error) {
	binding, err := state.ExportKeyingMaterial(proofLabel, header, sha256.Size)
	if err != nil {
		return nil, err
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(binding)
	return mac.Sum(nil), nil
}

func sendPathHello(w io.Writer, state tls.ConnectionState, credential *endpointCredential, visit visitID) error {
	if credential == nil {
		_, err := io.WriteString(w, pathHello)
		return err
	}
	role := byte(0)
	if credential.role == "backend" {
		role = 1
	}
	header := append([]byte{role, byte(len(credential.name))}, credential.name...)
	if visitProtocol(state.NegotiatedProtocol) {
		header = append(header, visit[:]...)
	}
	proof, err := credentialProof(state, header, credential.secret)
	if err != nil {
		return err
	}
	_, err = w.Write(append(header, proof...))
	return err
}

func authenticatePath(r io.Reader, state tls.ConnectionState, credentials map[string]string) (string, visitID, error) {
	var visit visitID
	withVisit := visitProtocol(state.NegotiatedProtocol)
	if state.NegotiatedProtocol != keyALPN && state.NegotiatedProtocol != keyTCPALPN && !withVisit {
		if len(state.PeerCertificates) == 0 {
			return "", visit, errors.New("multipath certificate unavailable")
		}
		if err := expectMarker(r, pathHello); err != nil {
			return "", visit, err
		}
		return legacySlot(state.PeerCertificates[0]), visit, nil
	}
	var prefix [2]byte
	if _, err := io.ReadFull(r, prefix[:]); err != nil {
		return "", visit, err
	}
	if prefix[0] > 1 || prefix[1] == 0 || prefix[1] > 64 || (withVisit && !concurrentProtocol(state.NegotiatedProtocol) && prefix[0] != 0) {
		return "", visit, errors.New("invalid multipath registration")
	}
	signed := int(prefix[1])
	if withVisit {
		signed += len(visit)
	}
	payload := make([]byte, signed+sha256.Size)
	if _, err := io.ReadFull(r, payload); err != nil {
		return "", visit, err
	}
	name := string(payload[:prefix[1]])
	secret := credentials[name]
	if secret == "" {
		return "", visit, errors.New("multipath authentication failed")
	}
	expected, err := credentialProof(state, append(prefix[:], payload[:signed]...), secret)
	if err != nil || !hmac.Equal(expected, payload[signed:]) {
		return "", visit, errors.New("multipath authentication failed")
	}
	if withVisit {
		copy(visit[:], payload[prefix[1]:signed])
		if visit == (visitID{}) && prefix[0] == 0 {
			return "", visit, errors.New("invalid multipath visit")
		}
	}
	role := "ingress"
	if prefix[0] == 1 {
		role = "backend"
	}
	return credentialSlot(name, role), visit, nil
}
