// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package credentials

import (
	"context"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

const secretServiceName = "org.freedesktop.secrets"
const secretServicePath dbus.ObjectPath = "/org/freedesktop/secrets"
const serviceInterface = "org.freedesktop.Secret.Service"
const collectionInterface = "org.freedesktop.Secret.Collection"
const itemInterface = "org.freedesktop.Secret.Item"

type secretService struct{}
type busSecret struct {
	Session     dbus.ObjectPath
	Parameters  []byte
	Value       []byte
	ContentType string
}

func newSecretService() Backend { return secretService{} }

// Every call is noninteractive: locked collections/items are reported without
// invoking Unlock or Prompt. The bus is scoped to a bounded operation context.
func withSecretBus(ctx context.Context, fn func(context.Context, *dbus.Conn, dbus.BusObject) error) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	conn, err := dbus.ConnectSessionBus(dbus.WithContext(ctx))
	if err != nil {
		return ErrUnavailable
	}
	defer func() { _ = conn.Close() }()
	return fn(ctx, conn, conn.Object(secretServiceName, secretServicePath))
}

func busError(err error) error {
	if err == nil {
		return nil
	}
	name := ""
	if value, ok := err.(dbus.Error); ok {
		name = value.Name
	}
	switch {
	case strings.Contains(name, "IsLocked"):
		return ErrLocked
	case strings.Contains(name, "AccessDenied"), strings.Contains(name, "NotAuthorized"):
		return ErrDenied
	case strings.Contains(name, "NoSuchObject"), strings.Contains(name, "UnknownObject"):
		return ErrMissing
	default:
		return ErrUnavailable
	}
}

func unlocked(ctx context.Context, conn *dbus.Conn, path dbus.ObjectPath, iface string) error {
	var value dbus.Variant
	if err := conn.Object(secretServiceName, path).CallWithContext(ctx, "org.freedesktop.DBus.Properties.Get", 0, iface, "Locked").Store(&value); err != nil {
		return busError(err)
	}
	locked, ok := value.Value().(bool)
	if !ok {
		return ErrCorrupt
	}
	if locked {
		return ErrLocked
	}
	return nil
}

func defaultCollection(ctx context.Context, conn *dbus.Conn, svc dbus.BusObject) (dbus.ObjectPath, error) {
	var path dbus.ObjectPath
	if err := svc.CallWithContext(ctx, serviceInterface+".ReadAlias", 0, "default").Store(&path); err != nil {
		return "", busError(err)
	}
	if path == "/" || !path.IsValid() {
		return "", ErrMissing
	}
	return path, unlocked(ctx, conn, path, collectionInterface)
}

func findItem(ctx context.Context, svc dbus.BusObject, ref string) (dbus.ObjectPath, error) {
	var open, locked []dbus.ObjectPath
	attributes := map[string]string{"application": "noca", "reference": ref}
	if err := svc.CallWithContext(ctx, serviceInterface+".SearchItems", 0, attributes).Store(&open, &locked); err != nil {
		return "", busError(err)
	}
	if len(locked) > 0 {
		return "", ErrLocked
	}
	if len(open) == 0 {
		return "", ErrMissing
	}
	if len(open) != 1 {
		return "", ErrConflict
	}
	return open[0], nil
}

func openSession(ctx context.Context, svc dbus.BusObject) (dbus.ObjectPath, error) {
	var output dbus.Variant
	var session dbus.ObjectPath
	if err := svc.CallWithContext(ctx, serviceInterface+".OpenSession", 0, "plain", dbus.MakeVariant("")).Store(&output, &session); err != nil {
		return "", busError(err)
	}
	return session, nil
}

func (secretService) Probe(ctx context.Context) error {
	return withSecretBus(ctx, func(ctx context.Context, conn *dbus.Conn, svc dbus.BusObject) error {
		_, err := defaultCollection(ctx, conn, svc)
		return err
	})
}

func (secretService) Read(ctx context.Context, ref string) ([]byte, error) {
	var result []byte
	err := withSecretBus(ctx, func(ctx context.Context, conn *dbus.Conn, svc dbus.BusObject) error {
		item, err := findItem(ctx, svc, ref)
		if err != nil {
			return err
		}
		if err := unlocked(ctx, conn, item, itemInterface); err != nil {
			return err
		}
		session, err := openSession(ctx, svc)
		if err != nil {
			return err
		}
		var secret busSecret
		if err := conn.Object(secretServiceName, item).CallWithContext(ctx, itemInterface+".GetSecret", 0, session).Store(&secret); err != nil {
			return busError(err)
		}
		if len(secret.Value) == 0 || len(secret.Value) > MaxBytes {
			return ErrCorrupt
		}
		result = secret.Value
		return nil
	})
	return result, err
}

func (secretService) Create(ctx context.Context, ref string, value []byte) error {
	return withSecretBus(ctx, func(ctx context.Context, conn *dbus.Conn, svc dbus.BusObject) error {
		if err := requireMissingItem(ctx, svc, ref); err != nil {
			return err
		}
		collection, err := defaultCollection(ctx, conn, svc)
		if err != nil {
			return err
		}
		session, err := openSession(ctx, svc)
		if err != nil {
			return err
		}
		properties := map[string]dbus.Variant{
			itemInterface + ".Label":      dbus.MakeVariant("NOCA credential"),
			itemInterface + ".Attributes": dbus.MakeVariant(map[string]string{"application": "noca", "reference": ref}),
		}
		var item, prompt dbus.ObjectPath
		secret := busSecret{session, []byte{}, value, "application/octet-stream"}
		if err := conn.Object(secretServiceName, collection).CallWithContext(ctx, collectionInterface+".CreateItem", 0, properties, secret, false).Store(&item, &prompt); err != nil {
			return busError(err)
		}
		if prompt != "/" {
			return ErrDenied
		}
		if !item.IsValid() || item == "/" {
			return ErrCorrupt
		}
		return nil
	})
}

func (secretService) Delete(ctx context.Context, ref string) error {
	return withSecretBus(ctx, func(ctx context.Context, conn *dbus.Conn, svc dbus.BusObject) error {
		item, err := findItem(ctx, svc, ref)
		if err == ErrMissing {
			return nil
		}
		if err != nil {
			return err
		}
		var prompt dbus.ObjectPath
		if err := conn.Object(secretServiceName, item).CallWithContext(ctx, itemInterface+".Delete", 0).Store(&prompt); err != nil {
			return busError(err)
		}
		if prompt != "/" {
			return ErrDenied
		}
		return nil
	})
}

func requireMissingItem(ctx context.Context, svc dbus.BusObject, ref string) error {
	if _, err := findItem(ctx, svc, ref); err != ErrMissing {
		if err == nil {
			return ErrConflict
		}
		return err
	}
	return nil
}
