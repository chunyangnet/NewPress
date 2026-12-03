"""Render a seated corgi with four tail positions for the meadow."""
from studio import ASSETS, TEMP, bpy, scene, cam, Vector, Matrix, Image, pi, cos, sin, ball, box, rod, line, mesh_obj, RX, RY, DX, DY

right=Vector((RX,RY,0));forward=Vector((DX,DY,0));origin=Vector((0,0,0));fur='D9954F';gold='E8B778';white='FFF0D8';brown='50382F'
def p(h,d,z):return right*h+forward*d+Vector((0,0,z))
def orb(h,d,z,size,mat,tilt=0):
    ob=ball(p(h,d,z),size,mat,sub=3);from math import atan2
    ob.rotation_euler=(tilt,0,atan2(RY,RX));return ob

def ear(h):
    side=1 if h>0 else -1
    coords=[(h-side*.17,-.025,1.13),(h+side*.13,-.045,1.18),(h+side*.18,-.065,1.59),(h+side*.15,-.03,1.61),(h-side*.045,.005,1.38)]
    verts=[p(x,y+off,z) for off in [-.035,.073] for x,y,z in coords];faces=[tuple(range(4,-1,-1)),tuple(range(5,10))]+[(i,(i+1)%5,(i+1)%5+5,i+5) for i in range(5)];ob=mesh_obj('Pricked ear',verts,faces,fur);mod=ob.modifiers.new('Soft ear edges','BEVEL');mod.width=.04;mod.segments=3
    mesh_obj('Warm inside of ear',[p(h-side*.055,.08,1.235),p(h+side*.09,.08,1.254),p(h+side*.13,.045,1.515)],[(0,1,2)],'D99783')

def dog(frame):
    orb(0,-.06,.46,(.35,.33,.43),fur);orb(0,.17,.48,(.275,.235,.38),white)
    for s in [-1,1]:
        orb(s*.248,-.015,.22,(.195,.224,.185),fur);orb(s*.15,.254,.187,(.098,.104,.15),white);orb(s*.156,.29,.102,(.12,.16,.086),white)
    rod(p(0,0,.67),p(0,0,.81),.26,'6E9D89',.28,n=32);mesh_obj('Knotted kerchief',[p(-.215,.204,.79),p(.22,.204,.79),p(.074,.322,.49)],[(0,1,2)],'7DAC98')
    orb(0,0,1.035,(.407,.302,.318),gold);ear(-.245);ear(.245)
    orb(0,.24,1.104,(.078,.071,.18),white,tilt=-.25)
    for s in [-1,1]:
        orb(s*.18,.242,1.071,(.056,.047,.063),brown);orb(s*.18-.012,.284,1.092,(.015,.012,.016),'FFF4D8');orb(s*.21,.183,1.177,(.071,.029,.030),white)
        orb(s*.12,.248,.919,(.150,.137,.109),white)
    orb(0,.376,.996,(.063,.037,.047),brown);orb(-.015,.397,1.01,(.016,.009,.009),'987561');orb(0,.355,.873,(.042,.023,.046),'DA8C80');line([p(-.095,.363,.914),p(-.049,.382,.896),p(0,.383,.912),p(.039,.382,.891),p(.08,.367,.908)],.009,brown)
    angle=[-.24,-.04,.24,.05][frame];base=p(.22,-.20,.34);mid=p(.43,-.22+angle*.42,.56+angle*.13);tip=p(.46+angle*.16,-.19+angle*.65,.75+angle*.21)
    for a,b,r,m in [(base,mid,.113,fur),(mid,tip,.092,white)]:
        ob=ball((a+b)*.5,(r,r,(b-a).length*.64),m);ob.rotation_euler=(b-a).to_track_quat('Z','Y').to_euler()

cam.data.ortho_scale=8;scene.render.resolution_x=1024;scene.render.resolution_y=256;scene.render.resolution_percentage=100;scene.render.film_transparent=True;scene.render.image_settings.color_mode='RGBA';scene.cycles.samples=30
bpy.context.view_layer.update();up=cam.rotation_euler.to_quaternion()@Vector((0,1,0));center=Vector((0,0,.25));
for i in range(4):
    before=set(scene.objects);dog(i);parts=[o for o in scene.objects if o not in before];bpy.context.view_layer.update();tx=Matrix.Translation(center+right*((i-1.5)*2)-up*.70)@Matrix.Scale(1.17,4)
    for ob in parts:ob.matrix_world=tx@ob.matrix_world
scene.render.filepath=str(TEMP/'corgi.png');bpy.ops.render.render(write_still=True);Image.open(scene.render.filepath).save(ASSETS/'corgi.webp','WEBP',quality=94,method=6)
