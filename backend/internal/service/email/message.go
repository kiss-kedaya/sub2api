package email

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net/mail"
	"strings"
	"time"
)

type smtpMessage struct {
	envelopeFrom string
	envelopeTo   string
	data         []byte
}

// ContainsSMTPUnsafeChars reports whether v contains CR, LF, or NUL bytes.
func ContainsSMTPUnsafeChars(v string) bool {
	return strings.ContainsAny(v, "\r\n\x00")
}

// ValidateSMTPNoCRLF rejects CR, LF, and NUL bytes across SMTP configuration
// and header fields to block SMTP command/header injection.
func ValidateSMTPNoCRLF(host, username, from, fromName, to, subject string) error {
	for _, v := range []string{host, username, from, fromName, to, subject} {
		if ContainsSMTPUnsafeChars(v) {
			return ErrSubsiteSMTPHeaderInjection
		}
	}
	return nil
}

func buildSMTPMessage(config *SMTPConfig, to, subject, body string) (smtpMessage, error) {
	if config == nil {
		return smtpMessage{}, errors.New("missing SMTP configuration")
	}
	if ContainsSMTPUnsafeChars(config.Host) || ContainsSMTPUnsafeChars(config.Username) {
		return smtpMessage{}, ErrSubsiteSMTPHeaderInjection
	}
	if ContainsSMTPUnsafeChars(config.From) {
		return smtpMessage{}, fmt.Errorf("invalid SMTP from address: contains a line break")
	}
	if ContainsSMTPUnsafeChars(to) {
		return smtpMessage{}, fmt.Errorf("invalid SMTP recipient address: contains a line break")
	}

	fromAddress, err := ParseSMTPAddress(config.From, "from")
	if err != nil {
		return smtpMessage{}, err
	}
	recipientAddress, err := ParseSMTPAddress(to, "recipient")
	if err != nil {
		return smtpMessage{}, err
	}
	messageID, err := generateEmailMessageID(fromAddress.Address, config.Host)
	if err != nil {
		return smtpMessage{}, fmt.Errorf("generate message ID: %w", err)
	}

	fromName := SanitizeEmailHeader(config.FromName)
	if strings.TrimSpace(fromName) == "" {
		fromName = fromAddress.Name
	}
	fromHeader := (&mail.Address{
		Name:    fromName,
		Address: fromAddress.Address,
	}).String()
	toHeader := (&mail.Address{
		Name:    recipientAddress.Name,
		Address: recipientAddress.Address,
	}).String()
	subjectHeader := mime.QEncoding.Encode("UTF-8", SanitizeEmailHeader(subject))

	var message bytes.Buffer
	fmt.Fprintf(&message, "From: %s\r\n", fromHeader)
	fmt.Fprintf(&message, "To: %s\r\n", toHeader)
	fmt.Fprintf(&message, "Date: %s\r\n", time.Now().UTC().Format(time.RFC1123Z))
	fmt.Fprintf(&message, "Message-ID: %s\r\n", messageID)
	fmt.Fprintf(&message, "Subject: %s\r\n", subjectHeader)
	fmt.Fprint(&message, "MIME-Version: 1.0\r\n")

	plainText := htmlToPlainText(body)
	if plainText != "" {
		boundary, err := generateMIMEBoundary()
		if err != nil {
			return smtpMessage{}, fmt.Errorf("generate MIME boundary: %w", err)
		}
		fmt.Fprintf(&message, "Content-Type: multipart/alternative; boundary=%q\r\n\r\n", boundary)

		fmt.Fprintf(&message, "--%s\r\n"+
			"Content-Type: text/plain; charset=UTF-8\r\n"+
			"Content-Transfer-Encoding: quoted-printable\r\n\r\n", boundary)
		if err := writeQuotedPrintableBody(&message, plainText); err != nil {
			return smtpMessage{}, fmt.Errorf("encode plain text email body: %w", err)
		}

		fmt.Fprintf(&message, "\r\n--%s\r\n"+
			"Content-Type: text/html; charset=UTF-8\r\n"+
			"Content-Transfer-Encoding: quoted-printable\r\n\r\n", boundary)
		if err := writeQuotedPrintableBody(&message, body); err != nil {
			return smtpMessage{}, fmt.Errorf("encode email body: %w", err)
		}
		fmt.Fprintf(&message, "\r\n--%s--\r\n", boundary)
	} else {
		fmt.Fprint(&message, "Content-Type: text/html; charset=UTF-8\r\n"+
			"Content-Transfer-Encoding: quoted-printable\r\n\r\n")
		if err := writeQuotedPrintableBody(&message, body); err != nil {
			return smtpMessage{}, fmt.Errorf("encode email body: %w", err)
		}
	}

	return smtpMessage{
		envelopeFrom: fromAddress.Address,
		envelopeTo:   recipientAddress.Address,
		data:         message.Bytes(),
	}, nil
}

func writeQuotedPrintableBody(dst *bytes.Buffer, content string) error {
	bodyWriter := quotedprintable.NewWriter(dst)
	if _, err := bodyWriter.Write([]byte(content)); err != nil {
		return err
	}
	return bodyWriter.Close()
}

func generateMIMEBoundary() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "sub2api-" + hex.EncodeToString(b), nil
}

// ParseSMTPAddress parses and validates an SMTP header/envelope address.
func ParseSMTPAddress(value, field string) (*mail.Address, error) {
	if strings.ContainsAny(value, "\r\n") {
		return nil, fmt.Errorf("invalid SMTP %s address: contains a line break", field)
	}

	cleaned := strings.TrimSpace(value)
	address, err := mail.ParseAddress(cleaned)
	if err != nil || strings.TrimSpace(address.Address) == "" {
		if err == nil {
			err = fmt.Errorf("address is empty")
		}
		return nil, fmt.Errorf("invalid SMTP %s address: %w", field, err)
	}
	return address, nil
}

func generateEmailMessageID(fromAddress, smtpHost string) (string, error) {
	randomID := make([]byte, 16)
	if _, err := rand.Read(randomID); err != nil {
		return "", err
	}

	domain := strings.TrimSpace(SanitizeEmailHeader(smtpHost))
	if at := strings.LastIndexByte(fromAddress, '@'); at >= 0 && at < len(fromAddress)-1 {
		domain = fromAddress[at+1:]
	}
	domain = strings.Trim(domain, "[]<>")
	if domain == "" {
		domain = "localhost"
	}

	return fmt.Sprintf("<%s@%s>", hex.EncodeToString(randomID), domain), nil
}
