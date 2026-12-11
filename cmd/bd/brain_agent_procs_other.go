//go:build !darwin && !linux

package main

func readAgentPaths() ([]verifyAgentPath, error) { return nil, errAgentPathsUnsupported }
