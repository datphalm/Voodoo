# Scope and rollback

Use voodoo for development, accessibility and QA on software and data you own or have permission to test. Follow the application's terms and any organizational testing rules. Use disposable profiles, test accounts and backed-up data.

Undo removes tracked hooks and resources and restores watched state while the required targets remain available. It cannot recall delivered messages, reverse external requests or recover arbitrary side effects of scripts, input events or driver code. Navigation, concurrent edits, a crash or an application update can invalidate a rollback. Review errors before resuming a session.

Keep the original `.orig.bak` backup for any legacy ASAR modification until restoration is verified. A profile, tape or report you created can persist after undo.
