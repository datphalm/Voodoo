package main

func network(c client) error {
	if err := c.read("server"); err != nil {
		return err
	}
	for _, name := range []string{"openssl", "schannel"} {
		if _, err := c.invoke("pin.reject", args{"backend": name}); err != nil {
			return err
		}
	}
	message := args{"body": "{\"message\":\"hello\"}"}
	if _, err := c.invoke("batch", message); err != nil {
		return err
	}
	rule, err := c.invoke("rule.add", args{"field": "message", "from": "hello", "to": "hello from VDP", "scope": "both"})
	if err != nil {
		return err
	}
	if _, err = c.invoke("batch", message); err != nil {
		return err
	}
	if _, err = c.invoke("recipe.export", args{}); err != nil {
		return err
	}
	if err = c.rollback(rule); err != nil {
		return err
	}
	if _, err = c.invoke("batch", message); err != nil {
		return err
	}
	return c.read("server")
}
