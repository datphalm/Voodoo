package main

const greenHLSL = "float4 main() : SV_Target { return float4(0,1,0,1); }"

var green = map[string]string{
	"dx11":   greenHLSL,
	"dx12":   greenHLSL,
	"vulkan": "#version 450\nlayout(location=0) out vec4 color; void main(){color=vec4(0,1,0,1);}",
	"opengl": "#version 330 core\nout vec4 color; void main(){color=vec4(0,1,0,1);}",
}

func graphics(c client, source string) error {
	if err := c.read("stats"); err != nil {
		return err
	}
	a := args{"source": source}
	shader, err := c.invoke("shader.push", a)
	if err != nil {
		return err
	}
	if err = c.read("pixel"); err != nil {
		return err
	}
	wire, err := c.write("wireframe", true)
	if err != nil {
		return err
	}
	if err = c.read("stats"); err != nil {
		return err
	}
	if err = c.rollback(wire); err != nil {
		return err
	}
	if err = c.rollback(shader); err != nil {
		return err
	}
	if err = c.read("stats"); err != nil {
		return err
	}
	_, err = c.invoke("recipe.export", a)
	return err
}
