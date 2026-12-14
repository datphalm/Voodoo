package main

func managed(c client, backend string) error {
	path := args{"path": "/root/player/score"}
	if err := c.read("pid"); err != nil {
		return err
	}
	if err := c.read("evidence"); err != nil {
		return err
	}
	if _, err := c.invoke("lookup", path); err != nil {
		return err
	}
	player := c
	player.node = "player"
	change, err := player.write("score", 325)
	if err != nil {
		return err
	}
	if backend != "unreal" && backend != "unity" {
		if _, err := c.invoke("gc", args{}); err != nil {
			return err
		}
	} else {
		if _, err := c.invoke("lookup", args{"path": "/root/player/transform/x"}); err != nil {
			return err
		}
	}
	if err = player.read("score"); err != nil {
		return err
	}
	if err = c.rollback(change); err != nil {
		return err
	}
	if err = player.read("score"); err != nil {
		return err
	}
	_, err = c.invoke("recipe.export", args{"path": path["path"], "value": 325})
	return err
}
