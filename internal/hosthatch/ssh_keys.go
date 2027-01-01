// SPDX-License-Identifier: MPL-2.0

package hosthatch

import (
	"context"
	"errors"
	"fmt"
	"net/http"
)

// SSHKey is an SSH key of a project.
type SSHKey struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	// PublicKey is in OpenSSH format, without a comment.
	PublicKey string `json:"public_key"`
	// Fingerprint is nil for a key the API would refuse today.
	Fingerprint *string `json:"fingerprint"`
	CreatedAt   string  `json:"created_at"`
}

// CreateSSHKey adds a public key to a project. A key the project already has
// is a CodeKeyExists error.
func (c *Client) CreateSSHKey(ctx context.Context, project, name, publicKey string) (*SSHKey, error) {
	in := map[string]string{"name": name, "public_key": publicKey}
	var out SSHKey
	uncertain, err := c.do(ctx, http.MethodPost, projectPath(project)+"ssh-keys/", in, &out)
	if err == nil {
		return &out, nil
	}

	// When the answer to an earlier attempt was lost, the key that exists is
	// most likely the one that attempt added. The name tells it from a key that
	// was there before.
	var apiErr *Error
	if uncertain && errors.As(err, &apiErr) && apiErr.Code == CodeKeyExists && apiErr.KeyID != 0 {
		if key, getErr := c.GetSSHKey(ctx, project, apiErr.KeyID); getErr == nil && key.Name == name {
			return key, nil
		}
	}
	return nil, err
}

// GetSSHKey returns one of a project's SSH keys.
func (c *Client) GetSSHKey(ctx context.Context, project string, id int64) (*SSHKey, error) {
	var out SSHKey
	if _, err := c.do(ctx, http.MethodGet, sshKeyPath(project, id), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// RenameSSHKey changes a key's name, the only part of it that can change.
func (c *Client) RenameSSHKey(ctx context.Context, project string, id int64, name string) (*SSHKey, error) {
	var out SSHKey
	in := map[string]string{"name": name}
	if _, err := c.do(ctx, http.MethodPatch, sshKeyPath(project, id), in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteSSHKey removes a key from a project. Servers installed with it keep it.
func (c *Client) DeleteSSHKey(ctx context.Context, project string, id int64) error {
	_, err := c.do(ctx, http.MethodDelete, sshKeyPath(project, id), nil, nil)
	return err
}

func sshKeyPath(project string, id int64) string {
	return fmt.Sprintf("%sssh-keys/%d/", projectPath(project), id)
}
