//go:build !windows

package main

import "fmt"

func protect(b []byte) ([]byte, error)   { return b, nil }
func unprotect(b []byte) ([]byte, error) { return b, nil }
func installTask() error                 { return nil }
func removeTask() error                  { return nil }
func messageBox(t, s string, bad bool)   { fmt.Println(t, "|", s) }
func openFile(path string) error         { return nil }
func desktop() string                    { return env("FW_DESKTOP", home()) }
func showFile(path string)               {}
func startImport()                       {}
