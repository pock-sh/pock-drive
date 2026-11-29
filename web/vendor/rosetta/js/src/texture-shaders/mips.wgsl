// SPDX-License-Identifier: MIT
// Area box filter, including odd edges; sRGB colour filters in linear light.
override SRGB: bool = false;
override NORMAL: bool = false;
@group(0) @binding(0) var src: texture_2d<f32>;
@group(0) @binding(1) var dst: texture_storage_2d<rgba8unorm, write>;
fn linear(c: vec3<f32>) -> vec3<f32> {
  return select(pow((c + 0.055) / 1.055, vec3<f32>(2.4)), c / 12.92, c <= vec3<f32>(0.04045));
}
fn srgb(c: vec3<f32>) -> vec3<f32> {
  return select(1.055 * pow(max(c, vec3<f32>(0.0)), vec3<f32>(1.0 / 2.4)) - 0.055, c * 12.92, c <= vec3<f32>(0.0031308));
}
@compute @workgroup_size(8, 8)
fn main(@builtin(global_invocation_id) id: vec3<u32>) {
  let size = textureDimensions(dst);
  if (any(id.xy >= size)) { return; }
  let scale = vec2<f32>(textureDimensions(src)) / vec2<f32>(size);
  let lo = vec2<f32>(id.xy) * scale;
  let hi = vec2<f32>(id.xy + vec2<u32>(1u)) * scale;
  var sum = vec4<f32>(0.0);
  for (var y = u32(lo.y); y < u32(ceil(hi.y)); y++) {
    for (var x = u32(lo.x); x < u32(ceil(hi.x)); x++) {
      var c = textureLoad(src, vec2<u32>(x, y), 0);
      if (SRGB) { c = vec4<f32>(linear(c.rgb), c.a); }
      let weight = max(0.0, min(hi.x, f32(x + 1u)) - max(lo.x, f32(x)))
                 * max(0.0, min(hi.y, f32(y + 1u)) - max(lo.y, f32(y)));
      sum += c * weight;
    }
  }
  var c = sum / (scale.x * scale.y);
  if (SRGB) { c = vec4<f32>(srgb(c.rgb), c.a); }
  if (NORMAL) {
    let n = c.rgb * 2.0 - 1.0;
    c = vec4<f32>(select(vec3<f32>(0.5, 0.5, 1.0), n * inverseSqrt(max(dot(n,n), 1e-10)) * 0.5 + 0.5, dot(n,n) > 1e-10), c.a);
  }
  textureStore(dst, id.xy, c);
}
