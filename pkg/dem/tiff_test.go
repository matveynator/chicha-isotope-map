package dem

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"math"
	"testing"
)

func TestFloatPredictor(t *testing.T) {
	// Two floating-point samples, encoded in TIFF significance-plane order.
	expected:=[]byte{0,0,0x80,0x3f,0,0,0,0xc0}
	// Planes before differencing: 3f c0 80 00 00 00 00 00.
	encoded:=[]byte{0x3f,0x81,0xc0,0x80,0,0,0,0}
	if err:=undoPredictor(encoded,2,1,4,3,binary.LittleEndian);err!=nil {t.Fatal(err)}
	if !bytes.Equal(encoded,expected){t.Fatalf("float predictor: %x want %x",encoded,expected)}
}

func TestTIFFLZW(t *testing.T) {
	// Clear, A, B, AB, end. Codes remain nine bits in this fixture.
	var raw []byte
	var accumulator uint32
	bits:=0
	for _,code:=range []uint32{256,65,66,258,257} {
		accumulator=accumulator<<9|code;bits+=9
		for bits>=8 {bits-=8;raw=append(raw,byte(accumulator>>uint(bits)&255))}
	}
	if bits>0 {raw=append(raw,byte(accumulator<<uint(8-bits)&255))}
	decoded,err:=decodeTIFFLZW(raw,4)
	if err!=nil || string(decoded)!="ABAB" {t.Fatalf("LZW: %q %v",decoded,err)}
	if _,err:=decodeTIFFLZW(raw,3);err==nil {t.Fatal("oversized output accepted")}
}

func TestDEMTIFF(t *testing.T) {
	for _,test:=range []struct{
		model Model
		width,height,bits,format int
		metres float64
	}{
		{SRTM30,3601,3601,16,2,-25},
		{ASTER30,3601,3601,16,2,443},
		{Copernicus30,360,3600,32,3,200.25},
	}{
		t.Run(string(test.model),func(t *testing.T){
			raw:=syntheticTIFF(t,test.width,test.height,test.bits,test.format,test.metres)
			tile,err:=readTIFFBytes(raw,test.model,"N49E014")
			if err!=nil {t.Fatal(err)}
			result:=tile.at(.5,.5)
			if !result.Valid || result.Metres!=math.Round(test.metres){t.Fatalf("height: %+v",result)}
			if _,err:=readTIFFBytes(raw,test.model,"N48E014");err==nil {t.Fatal("wrong coordinates accepted")}
			if _,err:=readTIFFBytes(raw[:len(raw)/2],test.model,"N49E014");err==nil {t.Fatal("truncated TIFF accepted")}
		})
	}
}

func syntheticTIFF(t *testing.T,width,height,bits,format int,metres float64)[]byte{
	t.Helper()
	order:=binary.LittleEndian
	samples:=make([]byte,width*height*(bits/8))
	for offset:=0;offset<len(samples);offset+=bits/8 {
		if bits==16 {
			number:=int(metres)
			if number<0 {number+=65536}
			order.PutUint16(samples[offset:],uint16(number))
		}else{order.PutUint32(samples[offset:],math.Float32bits(float32(metres)))}
	}
	var compressed bytes.Buffer
	writer:=zlib.NewWriter(&compressed)
	if _,err:=writer.Write(samples);err!=nil {t.Fatal(err)}
	if err:=writer.Close();err!=nil {t.Fatal(err)}
	type entry struct{tag,kind uint16; count,value uint32}
	entries:=[]entry{
		{256,4,1,uint32(width)},{257,4,1,uint32(height)},{258,3,1,uint32(bits)},
		{259,3,1,8},{262,3,1,1},{273,4,1,0},{277,3,1,1},
		{278,4,1,uint32(height)},{279,4,1,uint32(compressed.Len())},{339,3,1,uint32(format)},
		{33550,12,3,0},{33922,12,6,0},{34735,3,8,0},
	}
	header:=8+2+len(entries)*12+4
	raw:=make([]byte,header+24+48+16)
	copy(raw,[]byte("II"))
	order.PutUint16(raw[2:],42)
	order.PutUint32(raw[4:],8)
	order.PutUint16(raw[8:],uint16(len(entries)))
	for index,tag:=range entries{
		switch tag.tag{
		case 273:tag.value=uint32(len(raw))
		case 33550:tag.value=uint32(header)
		case 33922:tag.value=uint32(header+24)
		case 34735:tag.value=uint32(header+24+48)
		}
		offset:=10+index*12
		order.PutUint16(raw[offset:],tag.tag)
		order.PutUint16(raw[offset+2:],tag.kind)
		order.PutUint32(raw[offset+4:],tag.count)
		order.PutUint32(raw[offset+8:],tag.value)
	}
	dx,dy:=1/float64(width-1),1/float64(height-1)
	if height==3600 {dx,dy=1/float64(width),1/float64(height)}
	for index,value:=range []float64{dx,dy,0,0,0,0,14,50,0}{
		order.PutUint64(raw[header+8*index:],math.Float64bits(value))
	}
	for index,value:=range []uint16{1,1,0,1,1025,0,1,2}{
		order.PutUint16(raw[header+72+2*index:],value)
	}
	return append(raw,compressed.Bytes()...)
}
