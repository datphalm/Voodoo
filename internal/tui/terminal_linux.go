package tui

import "syscall"

const getAttr, setAttr = syscall.TCGETS, syscall.TCSETS
