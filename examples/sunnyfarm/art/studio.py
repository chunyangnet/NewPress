"""Shared camera, lights, materials and mesh primitives for the farm artwork."""
import os
import math
import random
import json
import sys
from functools import lru_cache
from pathlib import Path
import bpy
import bmesh
from mathutils import Vector, Matrix
from bpy_extras.object_utils import world_to_camera_view
from PIL import Image

ROOT = Path(__file__).resolve().parents[1]
ASSETS = ROOT / 'assets'
TEMP = Path(os.environ.get('TEMP', '/tmp')) / 'sunnyfield-workshop'
TEMP.mkdir(exist_ok=True)
PREVIEW = os.getenv('FARM_PREVIEW') == '1'
rng = random.Random(913)
pi, sin, cos = math.pi, math.sin, math.cos
bpy.ops.wm.read_factory_settings(use_empty=True)
scene = bpy.context.scene

def linear(value):
    v = value / 255
    return v / 12.92 if v < .04045 else ((v + .055) / 1.055)**2.4

def color(hexcode):
    h = hexcode.lstrip('#')
    return tuple(linear(int(h[i:i+2],16)) for i in (0,2,4)) + (1.,)

@lru_cache(None)
def paint(hexcode, rough=.67):
    m = bpy.data.materials.new(hexcode); m.diffuse_color = color(hexcode); m.use_nodes = True
    bsdf = m.node_tree.nodes.get('Principled BSDF'); bsdf.inputs['Base Color'].default_value=m.diffuse_color
    bsdf.inputs['Roughness'].default_value=rough
    return m

def mottled(name, a, b, scale, detail=2, bump=0):
    m=bpy.data.materials.new(name); m.use_nodes=True; nodes=m.node_tree.nodes; links=m.node_tree.links
    p=nodes.get('Principled BSDF');p.inputs['Roughness'].default_value=.87
    tex=nodes.new('ShaderNodeTexCoord'); noise=nodes.new('ShaderNodeTexNoise');noise.inputs['Scale'].default_value=scale;noise.inputs['Detail'].default_value=detail
    links.new(tex.outputs['Object'],noise.inputs['Vector']);r=nodes.new('ShaderNodeValToRGB');r.color_ramp.elements[0].position=.20;r.color_ramp.elements[1].position=.80
    r.color_ramp.elements[0].color=color(a);r.color_ramp.elements[1].color=color(b);links.new(noise.outputs['Fac'],r.inputs['Fac']);links.new(r.outputs['Color'],p.inputs['Base Color'])
    if bump:
        fine=nodes.new('ShaderNodeTexNoise');fine.inputs['Scale'].default_value=28;fine.inputs['Detail'].default_value=1.2;links.new(tex.outputs['Object'],fine.inputs['Vector']);n=nodes.new('ShaderNodeBump');n.inputs['Strength'].default_value=.16;n.inputs['Distance'].default_value=bump;links.new(fine.outputs['Fac'],n.inputs['Height']);links.new(n.outputs['Normal'],p.inputs['Normal'])
    return m

def material(m): return paint(m) if isinstance(m,str) else m

def mesh_obj(name,verts,faces,mat,smooth=False):
    me=bpy.data.meshes.new(name);me.from_pydata(verts,[],faces);me.materials.append(material(mat));me.update()
    if smooth:
        for poly in me.polygons:poly.use_smooth=True
    return spawn(me,(0,0,0))

def spawn(mesh,loc,scale=(1,1,1),rot=(0,0,0)):
    obj=bpy.data.objects.new(mesh.name,mesh);scene.collection.objects.link(obj);obj.location=loc;obj.scale=scale;obj.rotation_euler=rot;return obj

@lru_cache(None)
def primitive(kind,mat,sub=2):
    bm=bmesh.new()
    if kind=='ball':bmesh.ops.create_uvsphere(bm,u_segments=14+sub*4,v_segments=8+sub*2,radius=1)
    else:bmesh.ops.create_icosphere(bm,subdivisions=sub,radius=1)
    me=bpy.data.meshes.new(kind);bm.to_mesh(me);bm.free();me.materials.append(material(mat))
    for p in me.polygons:p.use_smooth=True
    return me

def ball(loc,scale,mat,rot=(0,0,0),sub=2,ico=False):return spawn(primitive('leaf' if ico else 'ball',mat,sub),loc,scale,rot)

@lru_cache(None)
def boxmesh(size,r,mat):
    bm=bmesh.new();bmesh.ops.create_cube(bm,size=1);bmesh.ops.transform(bm,verts=bm.verts[:],matrix=Matrix.Diagonal(Vector((*size,1))))
    if r:bmesh.ops.bevel(bm,geom=bm.edges[:],offset=min(r,min(size)*.43),segments=3,profile=.5,affect='EDGES')
    me=bpy.data.meshes.new('rounded timber');bm.to_mesh(me);bm.free();me.materials.append(material(mat));return me

def box(loc,size,mat,r=.04,rot=(0,0,0)):return spawn(boxmesh(tuple(round(v,4) for v in size),r,mat),loc,rot=rot)

@lru_cache(None)
def cone_mesh(ratio,mat,n):
    bm=bmesh.new();bmesh.ops.create_cone(bm,cap_ends=True,cap_tris=False,segments=n,radius1=1,radius2=ratio,depth=1);me=bpy.data.meshes.new('turned wood');bm.to_mesh(me);bm.free();me.materials.append(material(mat))
    for p in me.polygons:p.use_smooth=len(p.vertices)==4
    return me

def rod(start,end,r,mat,r2=None,n=12):
    a,b=Vector(start),Vector(end);v=b-a;ob=spawn(cone_mesh(round((r2 if r2 is not None else r)/r,3),mat,n),(a+b)*.5,(r,r,max(.0001,v.length)));ob.rotation_euler=v.to_track_quat('Z','Y').to_euler();return ob

def line(points, radius, mat, cyclic=False):
    cu=bpy.data.curves.new('piping','CURVE');cu.dimensions='3D';cu.resolution_u=2;cu.bevel_depth=radius;cu.bevel_resolution=2
    sp=cu.splines.new('POLY');sp.points.add(len(points)-1)
    for knot,pt in zip(sp.points,points):knot.co=(*pt,1)
    sp.use_cyclic_u=cyclic;cu.materials.append(material(mat));obj=bpy.data.objects.new('piping',cu);scene.collection.objects.link(obj);return obj

# Orthographic camera: h,d are screen-right and ground-depth coordinates.
DX,DY=7/math.sqrt(149),-10/math.sqrt(149)
RX,RY=-DY,DX

def hd(h,d,z=0):return (RX*h+DX*d,RY*h+DY*d,z)
def aim(ob,point):ob.rotation_euler=(Vector(point)-ob.location).to_track_quat('-Z','Y').to_euler()
cam_data=bpy.data.cameras.new('Farm lens');cam=bpy.data.objects.new('Farm camera',cam_data);scene.collection.objects.link(cam);scene.camera=cam
cam.location=Vector((DX*23,DY*23,19.3));aim(cam,(0,0,.25));cam_data.type='ORTHO';cam_data.ortho_scale=20.8;cam_data.lens=35;cam_data.clip_end=200
scene.render.engine='CYCLES'; scene.cycles.samples=7 if PREVIEW else 34;scene.cycles.use_denoising=True;scene.cycles.max_bounces=3;scene.cycles.diffuse_bounces=2;scene.cycles.glossy_bounces=2;scene.cycles.transparent_max_bounces=3
try:
    prefs=bpy.context.preferences.addons['cycles'].preferences;prefs.compute_device_type='OPTIX';prefs.get_devices();gpu=False
    for device in prefs.devices:
        device.use=device.type=='OPTIX';gpu |= device.use
    if gpu:scene.cycles.device='GPU'
except (RuntimeError,AttributeError):pass
print('Farm renderer:',scene.cycles.device,flush=True)
scene.render.resolution_x=1920;scene.render.resolution_y=1080;scene.render.resolution_percentage=45 if PREVIEW else 100
scene.view_settings.view_transform='AgX';scene.view_settings.look='AgX - Medium High Contrast';scene.view_settings.exposure=-.30
world=bpy.data.worlds.new('Clear spring sky');world.use_nodes=True;world.node_tree.nodes.get('Background').inputs[0].default_value=(.72,.84,1,1);world.node_tree.nodes.get('Background').inputs[1].default_value=.62;scene.world=world
sun=bpy.data.lights.new('Afternoon sun','SUN');sun.energy=3.20;sun.angle=.13;sun.color=(1,.89,.69);so=bpy.data.objects.new('Afternoon sun',sun);scene.collection.objects.link(so);so.location=(-6,-8,15);aim(so,(1,1,0))
area=bpy.data.lights.new('Soft studio fill','AREA');area.energy=780;area.shape='DISK';area.size=10;ao=bpy.data.objects.new('Soft studio fill',area);scene.collection.objects.link(ao);ao.location=(4,-4,11);aim(ao,(0,0,0))

def proj(pt):
    p = world_to_camera_view(scene, cam, Vector(pt))
    return [round(p.x * scene.render.resolution_x, 3),
            round((1 - p.y) * scene.render.resolution_y, 3)]
