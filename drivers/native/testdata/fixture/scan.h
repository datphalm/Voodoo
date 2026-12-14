#ifndef VOODOO_NATIVE_SCAN_H
#define VOODOO_NATIVE_SCAN_H

int scan_init(void);
int scan_command(const char *line);
int scan_close(void);

#endif
