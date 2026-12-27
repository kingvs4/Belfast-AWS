package game
import "testing"
func TestProbe174(t *testing.T){
 g,player,_:=fullManualFixture(t); _=g
 t.Logf("skins=%d books=%v slots=%d",len(equipSkins),shipExpBooks,shipEquipSlots)
 tpl:=ownableShips[player.StarterShip]; t.Logf("tpl slotTypes1=%v",tpl.slotTypes(1))
 for id,s:=range equipSkins{ t.Logf("skin %d %+v",id,s); break }
 t.Logf("codes=%v",exchangeCodes)
}
