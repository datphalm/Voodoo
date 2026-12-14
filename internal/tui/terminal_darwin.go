package tui

import "syscall"

const getAttr, setAttr = syscall.TIOCGETA, syscall.TIOCSETA
