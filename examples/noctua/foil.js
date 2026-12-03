/* The wrapper is two deformable, double-sided foil sheets. Their shared edge
   is sampled from the same function, so the serrated tear closes exactly. */
(() => {
  'use strict';
  const vertexSource = `
    precision highp float;
    attribute vec4 aPoint; // horizontal position, row, strip flag, front/back
    uniform vec2 uScale, uPointer;
    uniform float uTime, uExit;
    uniform mediump float uTear;
    varying mediump vec2 vUV;
    varying mediump vec3 vNormal, vWorld;
    varying mediump float vFace;
    mat2 spin(float a) { return mat2(cos(a),sin(a),-sin(a),cos(a)); }
    float seam(float x) { return .082 + .0025*sin(x*192.)+.0013*sin(x*391.); }
    vec3 wrapper(vec2 grid,float strip,float face) {
      float x=grid.x, line=seam(x);
      float v=mix(mix(line,1.,grid.y),line*grid.y,strip);
      float vx=clamp(x,0.,1.), vy=clamp(v,0.,1.);
      float edge=min(vx,1.-vx), dist=min(vy,1.-vy);
      float mid=pow(max(0.,sin(vx*3.14159)*sin(vy*3.14159)),.60);
      float press=smoothstep(.045,.13,dist);
      float flutes=.0017*sin(x*420.)*(1.-press);
      float folds=(sin(x*48.+v*7.)+.4*sin(104.*x-v*13.))*.0065*exp(-edge*7.)*press;
      float crinkle=.005*sin(v*57.+x*14.)*exp(-edge*8.)*press;
      vec3 p=vec3((x-.5)*.7143*(1.-.023*sin(v*3.14159)),.5-v,
                  mix(-.017-.026*mid,.011+.065*mid,face)+folds+flutes+crinkle);
      float pulled=max(uTear-x,0.);
      if(strip>.5){
        float angle=pulled*5.4, lift=line-v;
        p.z+=.155*sin(pulled*3.7)+sin(angle)*lift;
        p.y+=.18*pow(pulled,.98)+.017*sin(pulled*5.)+lift*(cos(angle)-1.);
        p.x+=.52*pulled*pulled+.70*uExit;
        p.y+=.88*uExit;
      }else{
        float lip=sin(vx*3.14159)*exp(-max(0.,v-line)*18.)*smoothstep(0.,.2,pulled);
        p.y+=lip*mix(.012,-.024,face);
        p.z+=lip*mix(-.045,.055,face);
        p.x+=.014*lip*sin(uTear*6.);
        p.xy=spin(-.24*uExit)*p.xy;
        p.y-=1.32*uExit; p.x-=.17*uExit;
      }
      p.xy=spin(.026*sin(uTear*3.14159))*p.xy;
      p.xz=spin(.21-uPointer.x*.21+.072*sin(uTime*.57))*p.xz;
      p.yz=spin(.025+uPointer.y*.13+.037*sin(uTime*.73))*p.yz;
      p.xy=spin(-.095+.02*sin(uTime*.63)+uPointer.x*.025)*p.xy;
      p.y+=.011*sin(uTime*1.12);
      return p;
    }
    void main() {
      vec2 grid=aPoint.xy;float strip=aPoint.z,face=aPoint.w;
      vec3 p=wrapper(grid,strip,face);
      vec3 tx=wrapper(grid+vec2(.001,0.),strip,face)-wrapper(grid-vec2(.001,0.),strip,face);
      vec3 ty=wrapper(grid-vec2(0.,.001),strip,face)-wrapper(grid+vec2(0.,.001),strip,face);
      vNormal=normalize(cross(tx,ty));vWorld=p;vFace=face;
      vUV=vec2(grid.x,mix(mix(seam(grid.x),1.,grid.y),seam(grid.x)*grid.y,strip));
      gl_Position=vec4(p.xy*uScale*2.62/(2.62-p.z),-p.z*.65,1.);
    }`;
  const fragmentSource = `
    precision mediump float;
    uniform sampler2D uImage;
    uniform float uTear;
    varying mediump vec2 vUV;
    varying mediump vec3 vNormal,vWorld;
    varying mediump float vFace;
    void main(){
      vec4 print=texture2D(uImage,vUV);if(print.a<.27)discard;
      vec3 n=normalize(vNormal);
      vec3 view=normalize(vec3(0.,.1,2.7)-vWorld);
      vec3 reflected=reflect(-view,n);
      float broad=exp(-14.*pow(reflected.x+.43,2.))*smoothstep(-1.,.9,reflected.y+.5);
      float band=exp(-87.*pow(reflected.x-.30+reflected.y*.23,2.));
      float rim=pow(1.-max(0.,dot(view,n)),2.);
      float gilded=smoothstep(.15,.69,print.r);
      vec3 lit=print.rgb*(.87+.17*max(0.,dot(n,normalize(vec3(-.4,.7,1.)))));
      lit+=vec3(.79,.91,.79)*(broad*.135+band*.048)*(.54+.66*gilded);
      lit+=vec3(1.,.86,.60)*(gilded*(.07+band*.14)+rim*.20);
      float lip=(1.-smoothstep(0.,.006,abs(vUV.y-.082)))*smoothstep(0.,.13,uTear-vUV.x);
      lit+=vec3(.63,.66,.56)*lip*.76;
      lit=mix(vec3(.065,.099,.091)+.20*broad+print.rgb*.16,lit,smoothstep(.05,.95,vFace));
      gl_FragColor=vec4(lit,print.a);
    }`;

  function makeMesh() {
    const points = [],
      indices = [];
    function surface(cols, rows, point) {
      const base = points.length / 4;
      for (let row = 0; row <= rows; row++) {
        for (let col = 0; col <= cols; col++) points.push(...point(col / cols, row / rows));
      }
      for (let row = 0; row < rows; row++) {
        for (let col = 0; col < cols; col++) {
          const a = base + row * (cols + 1) + col,
            b = a + cols + 1;
          indices.push(a, b, a + 1, b, b + 1, a + 1);
        }
      }
    }
    for (const strip of [0, 1]) {
      for (const front of [0, 1]) {
        surface(88, strip ? 5 : front ? 38 : 17, (x, y) => [x, y, strip, front]);
      }
      for (const edge of [0, 1]) {
        surface(1, strip ? 4 : 28, (depth, y) => [edge, y, strip, depth]);
        // Leave the newly torn mouth open between the front and back sheets.
        if (edge === strip) continue;
        surface(88, 1, (x, depth) => [x, edge, strip, depth]);
      }
    }
    return { vertices: new Float32Array(points), triangles: new Uint16Array(indices) };
  }

  function createRenderer(gl, image) {
    function compile(type, source) {
      const shader = gl.createShader(type);
      gl.shaderSource(shader, source);
      gl.compileShader(shader);
      if (!gl.getShaderParameter(shader, gl.COMPILE_STATUS))
        throw Error(gl.getShaderInfoLog(shader));
      return shader;
    }
    const program = gl.createProgram();
    const vs = compile(gl.VERTEX_SHADER, vertexSource),
      fs = compile(gl.FRAGMENT_SHADER, fragmentSource);
    gl.attachShader(program, vs);
    gl.attachShader(program, fs);
    gl.linkProgram(program);
    if (!gl.getProgramParameter(program, gl.LINK_STATUS))
      throw Error(gl.getProgramInfoLog(program));
    gl.deleteShader(vs);
    gl.deleteShader(fs);
    gl.useProgram(program);
    const mesh = makeMesh();
    gl.bindBuffer(gl.ARRAY_BUFFER, gl.createBuffer());
    gl.bufferData(gl.ARRAY_BUFFER, mesh.vertices, gl.STATIC_DRAW);
    const pos = gl.getAttribLocation(program, 'aPoint');
    gl.enableVertexAttribArray(pos);
    gl.vertexAttribPointer(pos, 4, gl.FLOAT, false, 0, 0);
    gl.bindBuffer(gl.ELEMENT_ARRAY_BUFFER, gl.createBuffer());
    gl.bufferData(gl.ELEMENT_ARRAY_BUFFER, mesh.triangles, gl.STATIC_DRAW);
    const texture = gl.createTexture();
    gl.bindTexture(gl.TEXTURE_2D, texture);
    // A power-of-two atlas allows mipmaps even on WebGL 1 mobile devices.
    const atlas = document.createElement('canvas');
    atlas.width = 1024;
    atlas.height = 1024;
    atlas.getContext('2d').drawImage(image, 0, 0, atlas.width, atlas.height);
    gl.texImage2D(gl.TEXTURE_2D, 0, gl.RGBA, gl.RGBA, gl.UNSIGNED_BYTE, atlas);
    gl.generateMipmap(gl.TEXTURE_2D);
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MIN_FILTER, gl.LINEAR_MIPMAP_LINEAR);
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MAG_FILTER, gl.LINEAR);
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_S, gl.CLAMP_TO_EDGE);
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_T, gl.CLAMP_TO_EDGE);
    gl.enable(gl.DEPTH_TEST);
    gl.depthFunc(gl.LEQUAL);
    gl.clearColor(0, 0, 0, 0);
    const names = ['uScale', 'uPointer', 'uTime', 'uTear', 'uExit'];
    const uniforms = Object.fromEntries(
      names.map((name) => [name, gl.getUniformLocation(program, name)]),
    );
    return (state) => {
      gl.viewport(0, 0, gl.drawingBufferWidth, gl.drawingBufferHeight);
      gl.clear(gl.COLOR_BUFFER_BIT | gl.DEPTH_BUFFER_BIT);
      gl.uniform2f(
        uniforms.uScale,
        (2 * state.height) / state.width,
        (2 * state.height) / state.stageHeight,
      );
      gl.uniform2f(uniforms.uPointer, state.x, state.y);
      gl.uniform1f(uniforms.uTime, state.clock);
      gl.uniform1f(uniforms.uTear, state.tear);
      gl.uniform1f(uniforms.uExit, state.exit);
      gl.drawElements(gl.TRIANGLES, mesh.triangles.length, gl.UNSIGNED_SHORT, 0);
    };
  }

  class FoilStage {
    constructor(stage, canvas, fallback) {
      this.stage = stage;
      this.canvas = canvas;
      this.fallback = fallback;
      this.motion = matchMedia('(prefers-reduced-motion: reduce)');
      this.state = { tear: 0, exit: 0, clock: 0, width: 1, stageHeight: 1, height: 1, x: 0, y: 0 };
      this.target = { x: 0, y: 0 };
      this.frame = 0;
      this.visible = true;
      this.inView = true;
      this.lastTime = 0;
      this.fallback.style.setProperty('--foil-image', `url("${window.NOCTUA_FOIL}")`);
      const sourceStrip = fallback.querySelector('.wrapper-strip');
      this.strips = Array.from({ length: 16 }, (_, index) => {
        const el = sourceStrip.cloneNode();
        const x = index * 6.25;
        el.style.clipPath = `polygon(${x}% 0,${x + 6.4}% 0,${x + 6.4}% 8.4%,${x}% 8.2%)`;
        fallback.append(el);
        return el;
      });
      sourceStrip.remove();
      this.fallbackBody = fallback.querySelector('.wrapper-body');
      const image = new Image();
      const setup = () => {
        try {
          const gl = canvas.getContext('webgl', {
            alpha: true,
            antialias: true,
            powerPreference: 'low-power',
            premultipliedAlpha: false,
          });
          if (!gl) return;
          this.renderGL = createRenderer(gl, image);
          fallback.hidden = true;
          canvas.hidden = !this.visible;
        } catch {
          this.renderGL = null;
          fallback.hidden = !this.visible;
        }
        this.invalidate();
      };
      image.onload = setup;
      image.src = window.NOCTUA_FOIL;
      canvas.addEventListener('webglcontextlost', (e) => {
        e.preventDefault();
        this.renderGL = null;
        fallback.hidden = !this.visible;
        canvas.hidden = true;
        this.invalidate();
      });
      canvas.addEventListener('webglcontextrestored', setup);
      new ResizeObserver(() => this.resize()).observe(stage);
      new IntersectionObserver((entries) => {
        this.inView = entries[0].isIntersecting;
        this.invalidate();
      }).observe(stage);
      document.addEventListener('visibilitychange', () => this.invalidate());
      this.motion.addEventListener('change', () => this.invalidate());
      this.resize();
    }
    resize() {
      const width = this.stage.clientWidth,
        height = this.stage.clientHeight;
      if (!width || !height) return;
      this.state.width = width;
      this.state.stageHeight = height;
      this.state.height = Math.min(height * 0.82, width * 1.01, 465);
      this.stage.style.setProperty('--object-h', `${this.state.height}px`);
      this.stage.style.setProperty('--object-w', `${this.state.height * 0.7143}px`);
      const pixelRatio = Math.min(window.devicePixelRatio || 1, 1.8);
      this.canvas.width = Math.round(width * pixelRatio);
      this.canvas.height = Math.round(height * pixelRatio);
      this.invalidate();
    }
    pointer(x, y) {
      this.target = { x, y };
      this.invalidate();
    }
    set(tear, exit = 0) {
      this.state.tear = tear;
      this.state.exit = exit;
      this.invalidate();
    }
    show(visible) {
      this.visible = visible;
      this.canvas.hidden = !visible || !this.renderGL;
      this.fallback.hidden = !visible || Boolean(this.renderGL);
      this.invalidate();
    }
    pause(paused) {
      this.paused = paused;
      if (!paused) this.invalidate();
    }
    invalidate() {
      if (this.frame || !this.visible || !this.inView || this.paused || document.hidden) return;
      this.frame = requestAnimationFrame((time) => this.draw(time));
    }
    draw(time) {
      this.frame = 0;
      if (!this.visible || !this.inView || this.paused || document.hidden) return;
      const s = this.state,
        dt = Math.min(48, time - (this.lastTime || time));
      this.lastTime = time;
      const follow = 1 - Math.exp(-dt / 92);
      s.x += (this.target.x - s.x) * follow;
      s.y += (this.target.y - s.y) * follow;
      if (!this.motion.matches) s.clock += dt * 0.001;
      else {
        s.x = 0;
        s.y = 0;
        s.clock = 0;
      }
      if (this.renderGL) this.renderGL(s);
      else this.drawFallback(s);
      if (!this.motion.matches) this.invalidate();
    }
    drawFallback(s) {
      const float = Math.sin(s.clock * 1.12) * s.height * 0.011;
      this.fallback.style.transform = `translate(-50%,calc(-50% + ${float}px)) rotateZ(${5 + s.x * 1.5}deg) rotateY(${-12 + s.x * 12}deg) rotateX(${s.y * 6}deg)`;
      this.fallbackBody.style.transform = `translate(${-s.exit * 16}%,${s.exit * 130}%) rotateZ(${s.exit * 14}deg)`;
      this.strips.forEach((strip, i) => {
        const loose = Math.max(s.tear - i / 16, 0);
        strip.style.transform = `translate(${loose * loose * 25 + s.exit * 80}%,${-loose * 32 - s.exit * 60}%) rotateX(${loose * 48}deg)`;
      });
    }
  }
  window.NoctuaFoil = FoilStage;
})();
