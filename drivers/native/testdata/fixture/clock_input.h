#ifndef VOODOO_FIXTURE_CLOCK_INPUT_H
#define VOODOO_FIXTURE_CLOCK_INPUT_H

/* These three entry points run on the fixture's command thread. */
int clock_input_init(void);
int clock_input_command(const char *line);
int clock_input_close(void);

#endif
