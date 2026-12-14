#ifndef VOODOO_NATIVE_FIXTURE_PATCH_H
#define VOODOO_NATIVE_FIXTURE_PATCH_H

/* Single command-thread interface. The fixture accepts no external targets. */
int patch_init(void);
int patch_command(const char *line);
int patch_close(void);
int patch_mode(void);
int patch_value(void);
int patch_guarded(void);

#endif
